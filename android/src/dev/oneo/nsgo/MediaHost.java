package dev.oneo.nsgo;

import android.Manifest;
import android.app.Activity;
import android.content.ClipData;
import android.content.ContentResolver;
import android.content.ContentUris;
import android.content.ContentValues;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Matrix;
import android.media.ExifInterface;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.ext.SdkExtensions;
import android.provider.MediaStore;
import android.provider.OpenableColumns;
import android.util.Log;
import android.util.Size;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Supplier;

/**
 * Process-safe Android media & public storage bridge:
 * - "media.pick": opens the system Photo & Video Picker (with multi-select & preserved DATE_TAKEN).
 * - "media.save": saves received images, Motion Photos, or videos into MediaStore (Pictures/AirSend, Movies/AirSend).
 * - "media.to_jpeg": converts HEIC/HEIF/WebP/PNG stills (with EXIF orientation) to high-quality JPEG for Motion Photo muxing.
 * - "files.save_download": saves received documents/archives/APKs into public MediaStore.Downloads (Download/AirSend/<subdir>).
 * - "media.recent" & "media.request_perm": powers the Recent Photos strip (supporting Android 14+ partial photo access).
 */
final class MediaHost {
    static final int REQ_PICK_MEDIA = 0x4153;
    static final int REQ_PERM_PHOTOS = 0x4154;

    private static final class PendingStream {
        final Uri uri;
        final long expiresAtMs;

        PendingStream(Uri uri, long expiresAtMs) {
            this.uri = uri;
            this.expiresAtMs = expiresAtMs;
        }
    }

    private final Supplier<Activity> activitySupplier;
    private final Context appContext;
    private final ExecutorService ioPool = Executors.newCachedThreadPool(r -> {
        Thread t = new Thread(r, "airsend-media-io");
        t.setDaemon(true);
        return t;
    });
    private final ConcurrentHashMap<String, PendingStream> pendingStreams = new ConcurrentHashMap<>();
    private final SecureRandom streamRand = new SecureRandom();
    private ServerSocket streamServer;
    private int streamPort;
    private NsgoView.HostReply pendingPickReply;
    private NsgoView.HostReply pendingPermReply;

    MediaHost(Supplier<Activity> activitySupplier, Context context) {
        this.activitySupplier = activitySupplier;
        this.appContext = context.getApplicationContext();
    }

    MediaHost(Context context) {
        this.activitySupplier = () -> context instanceof Activity a ? a : MainActivity.currentActivity();
        this.appContext = context.getApplicationContext();
    }

    private Activity activeActivity() {
        return activitySupplier != null ? activitySupplier.get() : null;
    }

    NsgoView.HostHandler pickHandler() {
        return (data, reply) -> {
            if (pendingPickReply != null) {
                pendingPickReply.resolve(Map.of("ok", false, "canceled", true));
                pendingPickReply = null;
            }
            int limit = 200;
            if (data instanceof Map<?, ?> m && m.get("limit") instanceof Number n && n.intValue() > 0) {
                limit = n.intValue();
            }
            Intent intent;
            boolean photoPicker = Build.VERSION.SDK_INT >= 33
                    || (Build.VERSION.SDK_INT >= 30
                            && SdkExtensions.getExtensionVersion(Build.VERSION_CODES.R) >= 2);
            if (photoPicker && limit <= MediaStore.getPickImagesMaxLimit()) {
                intent = new Intent(MediaStore.ACTION_PICK_IMAGES);
                int max = Math.min(limit, MediaStore.getPickImagesMaxLimit());
                if (max > 1) {
                    intent.putExtra(MediaStore.EXTRA_PICK_IMAGES_MAX, max);
                }
            } else {
                intent = new Intent(Intent.ACTION_OPEN_DOCUMENT);
                intent.addCategory(Intent.CATEGORY_OPENABLE);
                intent.setType("*/*");
                intent.putExtra(Intent.EXTRA_MIME_TYPES, new String[] {"image/*", "video/*"});
                intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
            }
            Activity activity = activeActivity();
            if (activity == null) {
                reply.resolve(Map.of("ok", false, "error", "no active window"));
                return;
            }
            pendingPickReply = reply;
            try {
                activity.startActivityForResult(intent, REQ_PICK_MEDIA);
            } catch (Exception e) {
                pendingPickReply = null;
                reply.resolve(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
            }
        };
    }

    NsgoView.HostHandler requestPermHandler() {
        return (data, reply) -> {
            if (hasPhotoReadPermission()) {
                reply.resolve(Map.of("ok", true, "granted", true));
                return;
            }
            Activity activity = activeActivity();
            if (activity == null) {
                reply.resolve(Map.of("ok", false, "granted", false, "error", "no active window"));
                return;
            }
            if (pendingPermReply != null) {
                pendingPermReply.resolve(Map.of("ok", false, "granted", false));
            }
            pendingPermReply = reply;
            String[] perms;
            if (Build.VERSION.SDK_INT >= 34) {
                perms = new String[] {
                    Manifest.permission.READ_MEDIA_IMAGES,
                    Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED
                };
            } else if (Build.VERSION.SDK_INT >= 33) {
                perms = new String[] {Manifest.permission.READ_MEDIA_IMAGES};
            } else {
                perms = new String[] {Manifest.permission.READ_EXTERNAL_STORAGE};
            }
            activity.requestPermissions(perms, REQ_PERM_PHOTOS);
        };
    }

    boolean onRequestPermissionsResult(int request, String[] permissions, int[] results) {
        if (request != REQ_PERM_PHOTOS) return false;
        NsgoView.HostReply reply = pendingPermReply;
        pendingPermReply = null;
        if (reply != null) {
            reply.resolve(Map.of("ok", true, "granted", hasPhotoReadPermission()));
        }
        return true;
    }

    NsgoView.HostHandler saveHandler() {
        return (data, reply) -> {
            if (!(data instanceof Map<?, ?> m)) {
                reply.resolve(Map.of("ok", false, "error", "bad payload"));
                return;
            }
            String path = str(m.get("path"));
            String name = str(m.get("name"));
            String mime = str(m.get("mime"));
            long modUnix = 0L;
            if (m.get("modUnix") instanceof Number n) {
                modUnix = n.longValue();
            }
            final long captureSec = modUnix;
            if (path.isEmpty()) {
                reply.resolve(Map.of("ok", false, "error", "empty path"));
                return;
            }
            new Thread(() -> {
                try {
                    Uri saved = saveToMediaStore(path, name, mime, captureSec);
                    reply.resolve(Map.of("ok", true, "uri", saved.toString()));
                } catch (Exception e) {
                    reply.resolve(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
                }
            }, "airsend-media-save").start();
        };
    }

    NsgoView.HostHandler toJpegHandler() {
        return (data, reply) -> {
            if (!(data instanceof Map<?, ?> m)) {
                reply.resolve(Map.of("ok", false, "error", "bad payload"));
                return;
            }
            String srcPath = str(m.get("path"));
            int quality = 95;
            if (m.get("quality") instanceof Number n && n.intValue() >= 50 && n.intValue() <= 100) {
                quality = n.intValue();
            }
            final int q = quality;
            new Thread(() -> {
                try {
                    Bitmap bmp = BitmapFactory.decodeFile(srcPath);
                    if (bmp == null) {
                        reply.resolve(Map.of("ok", false, "error", "decode failed"));
                        return;
                    }
                    bmp = applyExifOrientation(srcPath, bmp);
                    File out = new File(appContext.getCacheDir(), "motion_" + System.nanoTime() + ".jpg");
                    try (FileOutputStream fos = new FileOutputStream(out)) {
                        if (!bmp.compress(Bitmap.CompressFormat.JPEG, q, fos)) {
                            out.delete();
                            reply.resolve(Map.of("ok", false, "error", "encode failed"));
                            return;
                        }
                    } finally {
                        bmp.recycle();
                    }
                    reply.resolve(Map.of("ok", true, "path", out.getAbsolutePath()));
                } catch (Throwable t) {
                    reply.resolve(Map.of("ok", false, "error", String.valueOf(t.getMessage())));
                }
            }, "airsend-heic-jpeg").start();
        };
    }

    private static Bitmap applyExifOrientation(String path, Bitmap src) {
        try {
            ExifInterface exif = new ExifInterface(path);
            int ori = exif.getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL);
            Matrix m = new Matrix();
            switch (ori) {
                case ExifInterface.ORIENTATION_ROTATE_90 -> m.postRotate(90);
                case ExifInterface.ORIENTATION_ROTATE_180 -> m.postRotate(180);
                case ExifInterface.ORIENTATION_ROTATE_270 -> m.postRotate(270);
                case ExifInterface.ORIENTATION_FLIP_HORIZONTAL -> m.preScale(-1f, 1f);
                case ExifInterface.ORIENTATION_FLIP_VERTICAL -> m.preScale(1f, -1f);
                default -> {
                    return src;
                }
            }
            Bitmap rotated = Bitmap.createBitmap(src, 0, 0, src.getWidth(), src.getHeight(), m, true);
            if (rotated != src) {
                src.recycle();
            }
            return rotated;
        } catch (Throwable ignored) {
            return src;
        }
    }

    NsgoView.HostHandler saveDownloadHandler() {
        return (data, reply) -> {
            if (!(data instanceof Map<?, ?> m)) {
                reply.resolve(Map.of("ok", false, "error", "bad payload"));
                return;
            }
            String path = str(m.get("path"));
            String rel = str(m.get("relative"));
            String name = str(m.get("name"));
            String mime = str(m.get("mime"));
            long modUnix = 0L;
            if (m.get("modUnix") instanceof Number n) {
                modUnix = n.longValue();
            }
            final long modSec = modUnix;
            if (path.isEmpty()) {
                reply.resolve(Map.of("ok", false, "error", "empty path"));
                return;
            }
            new Thread(() -> {
                try {
                    Map<String, Object> saved = saveToPublicDownloads(path, rel, name, mime, modSec);
                    reply.resolve(saved);
                } catch (Exception e) {
                    reply.resolve(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
                }
            }, "airsend-download-save").start();
        };
    }

    private Map<String, Object> saveToPublicDownloads(String fromPath, String relativeSlash, String name, String mime, long modUnix) throws IOException {
        File src = new File(fromPath);
        if (!src.isFile()) {
            throw new IOException("missing source file");
        }
        String subDir = "";
        String cleanRel = relativeSlash.replace('\\', '/').trim();
        while (cleanRel.startsWith("/")) cleanRel = cleanRel.substring(1);
        int slash = cleanRel.lastIndexOf('/');
        if (slash > 0) {
            String candSub = cleanRel.substring(0, slash);
            if (!candSub.contains("..")) {
                subDir = candSub;
            }
            if (name.isEmpty()) {
                name = cleanRel.substring(slash + 1);
            }
        }
        if (name.isEmpty()) name = src.getName();
        if (mime.isEmpty()) mime = "application/octet-stream";

        if (Build.VERSION.SDK_INT >= 29) {
            ContentResolver resolver = appContext.getContentResolver();
            ContentValues values = new ContentValues();
            values.put(MediaStore.Downloads.DISPLAY_NAME, name);
            values.put(MediaStore.Downloads.MIME_TYPE, mime);
            String relTarget = Environment.DIRECTORY_DOWNLOADS + "/AirSend";
            if (!subDir.isEmpty()) {
                relTarget += "/" + subDir;
            }
            values.put(MediaStore.Downloads.RELATIVE_PATH, relTarget);
            values.put(MediaStore.Downloads.IS_PENDING, 1);
            if (modUnix > 0) {
                values.put(MediaStore.Downloads.DATE_MODIFIED, modUnix);
            }
            Uri created = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values);
            if (created == null) {
                throw new IOException("MediaStore.Downloads refused entry");
            }
            byte[] buf = new byte[65536];
            try (InputStream in = new FileInputStream(src);
                    OutputStream out = resolver.openOutputStream(created, "w")) {
                if (out == null) throw new IOException("Downloads output stream unavailable");
                int r;
                while ((r = in.read(buf)) > 0) {
                    out.write(buf, 0, r);
                }
            } catch (IOException | RuntimeException e) {
                try {
                    resolver.delete(created, null, null);
                } catch (RuntimeException ignored) {
                }
                throw e;
            }
            ContentValues done = new ContentValues();
            done.put(MediaStore.Downloads.IS_PENDING, 0);
            resolver.update(created, done, null, null);
            return Map.of("ok", true, "uri", created.toString(), "displayDir", relTarget);
        }

        if (appContext.checkSelfPermission(Manifest.permission.WRITE_EXTERNAL_STORAGE)
                == PackageManager.PERMISSION_GRANTED) {
            File pubBase = new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "AirSend");
            File targetDir = subDir.isEmpty() ? pubBase : new File(pubBase, subDir);
            if (!targetDir.isDirectory() && !targetDir.mkdirs()) {
                throw new IOException("cannot create public Download/AirSend directory");
            }
            File dst = new File(targetDir, name);
            int suffix = 1;
            String stem = name;
            String ext = "";
            int dot = name.lastIndexOf('.');
            if (dot > 0) {
                stem = name.substring(0, dot);
                ext = name.substring(dot);
            }
            while (dst.exists()) {
                dst = new File(targetDir, stem + " (" + suffix + ")" + ext);
                suffix++;
            }
            byte[] buf = new byte[65536];
            try (InputStream in = new FileInputStream(src);
                    OutputStream out = new FileOutputStream(dst)) {
                int r;
                while ((r = in.read(buf)) > 0) {
                    out.write(buf, 0, r);
                }
            }
            if (modUnix > 0) {
                dst.setLastModified(modUnix * 1000L);
            }
            Uri uri = FileProvider.uri(appContext, dst, dst.getName(), mime);
            return Map.of("ok", true, "uri", uri.toString(), "path", dst.getAbsolutePath());
        }
        throw new IOException("storage permission unavailable on API 28");
    }

    boolean onActivityResult(int request, int result, Intent data) {
        if (request != REQ_PICK_MEDIA) return false;
        NsgoView.HostReply reply = pendingPickReply;
        pendingPickReply = null;
        if (reply == null) return true;
        if (result != Activity.RESULT_OK || data == null) {
            reply.resolve(Map.of("ok", true, "files", List.of()));
            return true;
        }
        LinkedHashSet<Uri> uris = new LinkedHashSet<>();
        ClipData clip = data.getClipData();
        if (clip != null) {
            for (int i = 0; i < clip.getItemCount(); i++) {
                Uri u = clip.getItemAt(i).getUri();
                if (u != null) uris.add(u);
            }
        }
        if (data.getData() != null) {
            uris.add(data.getData());
        }
        if (uris.isEmpty()) {
            reply.resolve(Map.of("ok", true, "files", List.of()));
            return true;
        }
        new Thread(() -> {
            try {
                List<Map<String, Object>> staged = stagePickedUris(new ArrayList<>(uris));
                reply.resolve(Map.of("ok", true, "files", staged));
            } catch (Exception e) {
                reply.resolve(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
            }
        }, "airsend-media-pick").start();
        return true;
    }

    private List<Map<String, Object>> stagePickedUris(List<Uri> uris) throws IOException {
        ContentResolver resolver = appContext.getContentResolver();
        List<Map<String, Object>> out = new ArrayList<>(uris.size());
        File batchDir = null;
        byte[] buf = null;
        boolean ok = false;
        try {
            for (int i = 0; i < uris.size(); i++) {
                Uri u = uris.get(i);
                String name = queryDisplayName(resolver, u, i);
                long captureSec = queryCaptureSeconds(resolver, u);
                String mime = resolver.getType(u);
                if (mime == null) mime = "";
                long size = queryOpenableSize(resolver, u);
                if (size > 0) {
                    Map<String, Object> item = new HashMap<>();
                    item.put("uri", u.toString());
                    item.put("name", name);
                    item.put("mime", mime);
                    item.put("size", size);
                    if (captureSec > 0) {
                        item.put("modUnix", captureSec);
                    }
                    out.add(item);
                    continue;
                }
                if (batchDir == null) {
                    File base = new File(appContext.getCacheDir(), "airsend-picked");
                    if (!base.isDirectory() && !base.mkdirs()) {
                        throw new IOException("cannot create cache dir");
                    }
                    batchDir = Files.createTempDirectory(base.toPath(), "batch-").toFile();
                    buf = new byte[65536];
                }
                File dst = new File(batchDir, String.format(Locale.ROOT, "%04d-%s", i, name));
                try (InputStream in = resolver.openInputStream(u);
                        OutputStream os = new FileOutputStream(dst)) {
                    if (in == null) {
                        dst.delete();
                        continue;
                    }
                    int r;
                    while ((r = in.read(buf)) > 0) {
                        os.write(buf, 0, r);
                    }
                }
                if (captureSec > 0) {
                    dst.setLastModified(captureSec * 1000L);
                }
                Map<String, Object> item = new HashMap<>();
                item.put("path", dst.getAbsolutePath());
                item.put("name", name);
                item.put("mime", mime);
                item.put("size", dst.length());
                if (captureSec > 0) {
                    item.put("modUnix", captureSec);
                }
                out.add(item);
            }
            ok = true;
            return out;
        } finally {
            if (batchDir != null && (!ok || out.isEmpty())) {
                File[] children = batchDir.listFiles();
                if (children != null) {
                    for (File f : children) f.delete();
                }
                batchDir.delete();
            }
        }
    }

    private static long queryOpenableSize(ContentResolver resolver, Uri uri) {
        try (Cursor c = resolver.query(uri, new String[] {OpenableColumns.SIZE}, null, null, null)) {
            if (c != null && c.moveToFirst() && !c.isNull(0)) {
                return c.getLong(0);
            }
        } catch (RuntimeException ignored) {
        }
        return -1L;
    }

    private static long queryCaptureSeconds(ContentResolver resolver, Uri uri) {
        String[] cols = new String[] {
            MediaStore.MediaColumns.DATE_TAKEN,
            MediaStore.MediaColumns.DATE_MODIFIED
        };
        try (Cursor c = resolver.query(uri, cols, null, null, null)) {
            if (c != null && c.moveToFirst()) {
                if (!c.isNull(0)) {
                    long takenMs = c.getLong(0);
                    if (takenMs > 100_000_000_000L) return takenMs / 1000L;
                    if (takenMs > 100_000L) return takenMs;
                }
                if (!c.isNull(1)) {
                    long modSec = c.getLong(1);
                    if (modSec > 100_000_000_000L) return modSec / 1000L;
                    if (modSec > 100_000L) return modSec;
                }
            }
        } catch (RuntimeException ignored) {
        }
        return 0L;
    }

    private static String queryDisplayName(ContentResolver resolver, Uri uri, int idx) {
        String name = null;
        try (Cursor c = resolver.query(uri, new String[] {OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (c != null && c.moveToFirst() && !c.isNull(0)) {
                name = c.getString(0);
            }
        } catch (RuntimeException ignored) {
        }
        if (name == null || name.trim().isEmpty()) {
            name = uri.getLastPathSegment();
        }
        if (name != null) {
            name = name.replace('/', '_').replace('\\', '_').replace('\0', '_').trim();
        }
        if (name == null || name.isEmpty() || ".".equals(name) || "..".equals(name)) {
            name = "media_" + (idx + 1);
        }
        return name;
    }

    private Uri saveToMediaStore(String fromPath, String name, String mime, long modUnix) throws IOException {
        File src = new File(fromPath);
        if (name.isEmpty()) name = src.getName();
        boolean isVideo = mime.toLowerCase(Locale.ROOT).startsWith("video/");
        ContentResolver resolver = appContext.getContentResolver();
        ContentValues values = new ContentValues();
        Uri collection;
        if (isVideo) {
            collection = MediaStore.Video.Media.EXTERNAL_CONTENT_URI;
            values.put(MediaStore.Video.Media.DISPLAY_NAME, name);
            values.put(MediaStore.Video.Media.MIME_TYPE, mime);
            if (modUnix > 0) {
                values.put(MediaStore.Video.Media.DATE_TAKEN, modUnix * 1000L);
                values.put(MediaStore.Video.Media.DATE_MODIFIED, modUnix);
            }
            if (Build.VERSION.SDK_INT >= 29) {
                values.put(MediaStore.Video.Media.RELATIVE_PATH, Environment.DIRECTORY_MOVIES + "/AirSend");
                values.put(MediaStore.Video.Media.IS_PENDING, 1);
            }
        } else {
            collection = MediaStore.Images.Media.EXTERNAL_CONTENT_URI;
            values.put(MediaStore.Images.Media.DISPLAY_NAME, name);
            values.put(MediaStore.Images.Media.MIME_TYPE, mime.isEmpty() ? "image/jpeg" : mime);
            if (modUnix > 0) {
                values.put(MediaStore.Images.Media.DATE_TAKEN, modUnix * 1000L);
                values.put(MediaStore.Images.Media.DATE_MODIFIED, modUnix);
            }
            if (Build.VERSION.SDK_INT >= 29) {
                values.put(MediaStore.Images.Media.RELATIVE_PATH, Environment.DIRECTORY_PICTURES + "/AirSend");
                values.put(MediaStore.Images.Media.IS_PENDING, 1);
            }
        }
        Uri created = resolver.insert(collection, values);
        if (created == null) {
            throw new IOException("MediaStore refused to create entry");
        }
        byte[] buf = new byte[65536];
        try (InputStream in = new FileInputStream(src);
                OutputStream out = resolver.openOutputStream(created, "w")) {
            if (out == null) throw new IOException("MediaStore stream unavailable");
            int r;
            while ((r = in.read(buf)) > 0) {
                out.write(buf, 0, r);
            }
        } catch (IOException | RuntimeException e) {
            try {
                resolver.delete(created, null, null);
            } catch (RuntimeException ignored) {
            }
            throw e;
        }
        if (Build.VERSION.SDK_INT >= 29) {
            ContentValues done = new ContentValues();
            done.put(isVideo ? MediaStore.Video.Media.IS_PENDING : MediaStore.Images.Media.IS_PENDING, 0);
            resolver.update(created, done, null, null);
        }
        return created;
    }

    NsgoView.HostHandler recentHandler() {
        return (data, reply) -> ioPool.execute(() -> {
            try {
                if (!hasPhotoReadPermission()) {
                    reply.resolve(Map.of("ok", true, "permission", "not_determined", "items", List.of()));
                    return;
                }
                boolean partial = Build.VERSION.SDK_INT >= 34
                        && appContext.checkSelfPermission(Manifest.permission.READ_MEDIA_IMAGES)
                                != PackageManager.PERMISSION_GRANTED
                        && appContext.checkSelfPermission(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED)
                                == PackageManager.PERMISSION_GRANTED;
                int limit = 12;
                String knownVersion = "";
                if (data instanceof Map<?, ?> m) {
                    if (m.get("limit") instanceof Number n && n.intValue() > 0) {
                        limit = Math.min(n.intValue(), 16);
                    }
                    knownVersion = str(m.get("knownVersion"));
                }
                String versionKey = "";
                if (Build.VERSION.SDK_INT >= 30) {
                    try {
                        String ver = MediaStore.getVersion(appContext, MediaStore.VOLUME_EXTERNAL);
                        long gen = MediaStore.getGeneration(appContext, MediaStore.VOLUME_EXTERNAL);
                        versionKey = (partial ? "partial" : "full") + "|" + limit + "|" + ver + "|" + gen;
                    } catch (Throwable ignored) {
                    }
                }
                if (!versionKey.isEmpty() && versionKey.equals(knownVersion)) {
                    reply.resolve(Map.of(
                            "ok", true,
                            "permission", "granted",
                            "partial", partial,
                            "unchanged", true,
                            "version", versionKey));
                    return;
                }
                File thumbDir = new File(appContext.getCacheDir(), "recent-thumbs");
                thumbDir.mkdirs();
                List<Map<String, Object>> out = new ArrayList<>();
                ContentResolver resolver = appContext.getContentResolver();
                List<String> cols = new ArrayList<>();
                cols.add(MediaStore.Images.Media._ID);
                cols.add(MediaStore.Images.Media.DISPLAY_NAME);
                cols.add(MediaStore.Images.Media.DATE_MODIFIED);
                cols.add(MediaStore.Images.Media.DATE_TAKEN);
                cols.add(MediaStore.Images.Media.SIZE);
                if (Build.VERSION.SDK_INT >= 29) {
                    cols.add(MediaStore.Images.Media.RELATIVE_PATH);
                }
                Cursor cursor;
                if (Build.VERSION.SDK_INT >= 26) {
                    Bundle queryArgs = new Bundle();
                    queryArgs.putString(
                            ContentResolver.QUERY_ARG_SQL_SORT_ORDER,
                            MediaStore.Images.Media.DATE_ADDED + " DESC, " + MediaStore.Images.Media._ID + " DESC");
                    queryArgs.putInt(ContentResolver.QUERY_ARG_LIMIT, limit * 3);
                    cursor = resolver.query(
                            MediaStore.Images.Media.EXTERNAL_CONTENT_URI,
                            cols.toArray(new String[0]),
                            queryArgs,
                            null);
                } else {
                    cursor = resolver.query(
                            MediaStore.Images.Media.EXTERNAL_CONTENT_URI,
                            cols.toArray(new String[0]),
                            null,
                            null,
                            MediaStore.Images.Media.DATE_ADDED + " DESC, " + MediaStore.Images.Media._ID + " DESC");
                }
                try (Cursor c = cursor) {
                    if (c != null) {
                        int idCol = c.getColumnIndexOrThrow(MediaStore.Images.Media._ID);
                        int nameCol = c.getColumnIndex(MediaStore.Images.Media.DISPLAY_NAME);
                        int modCol = c.getColumnIndex(MediaStore.Images.Media.DATE_MODIFIED);
                        int takenCol = c.getColumnIndex(MediaStore.Images.Media.DATE_TAKEN);
                        int sizeCol = c.getColumnIndex(MediaStore.Images.Media.SIZE);
                        int relCol = Build.VERSION.SDK_INT >= 29 ? c.getColumnIndex(MediaStore.Images.Media.RELATIVE_PATH) : -1;
                        while (c.moveToNext() && out.size() < limit) {
                            if (relCol >= 0 && !c.isNull(relCol)) {
                                String relPath = c.getString(relCol);
                                if (relPath != null && relPath.contains("AirSend")) {
                                    continue;
                                }
                            }
                            long id = c.getLong(idCol);
                            String name = nameCol >= 0 ? c.getString(nameCol) : ("IMG_" + id + ".jpg");
                            if (name == null || name.isEmpty()) name = "IMG_" + id + ".jpg";
                            long modSec = (modCol >= 0 && !c.isNull(modCol)) ? c.getLong(modCol) : 0L;
                            long captureSec = modSec;
                            if (takenCol >= 0 && !c.isNull(takenCol)) {
                                long taken = c.getLong(takenCol);
                                if (taken > 100_000_000_000L) captureSec = taken / 1000L;
                                else if (taken > 100_000L) captureSec = taken;
                            }
                            long size = (sizeCol >= 0 && !c.isNull(sizeCol)) ? c.getLong(sizeCol) : 0L;
                            Uri contentUri = ContentUris.withAppendedId(
                                    MediaStore.Images.Media.EXTERNAL_CONTENT_URI, id);
                            File dst = new File(thumbDir, "t_" + id + "_" + modSec + ".jpg");
                            if (!dst.exists() || dst.length() == 0) {
                                Bitmap bmp = loadRecentThumbBitmap(resolver, contentUri, id);
                                if (bmp == null) continue;
                                try (FileOutputStream fos = new FileOutputStream(dst)) {
                                    bmp.compress(Bitmap.CompressFormat.JPEG, 80, fos);
                                } finally {
                                    bmp.recycle();
                                }
                            }
                            Map<String, Object> row = new HashMap<>();
                            row.put("id", String.valueOf(id));
                            row.put("uri", contentUri.toString());
                            row.put("thumbPath", dst.getAbsolutePath());
                            row.put("name", name);
                            if (captureSec > 0) row.put("modUnix", (double) captureSec);
                            if (size > 0) row.put("size", size);
                            out.add(row);
                        }
                    }
                }
                Map<String, Object> res = new HashMap<>();
                res.put("ok", true);
                res.put("permission", "granted");
                res.put("partial", partial);
                res.put("version", versionKey);
                res.put("items", out);
                reply.resolve(res);
            } catch (Exception e) {
                reply.resolve(Map.of("ok", false, "items", List.of(), "error", String.valueOf(e.getMessage())));
            }
        });
    }

    @SuppressWarnings("deprecation")
    private static Bitmap loadRecentThumbBitmap(ContentResolver resolver, Uri contentUri, long id) {
        if (Build.VERSION.SDK_INT >= 29) {
            try {
                return resolver.loadThumbnail(contentUri, new Size(168, 168), null);
            } catch (Exception ignored) {
                return null;
            }
        }
        try {
            return MediaStore.Images.Thumbnails.getThumbnail(
                    resolver, id, MediaStore.Images.Thumbnails.MINI_KIND, null);
        } catch (Exception ignored) {
            return null;
        }
    }

    private synchronized int ensureStreamServer() throws IOException {
        if (streamServer != null && !streamServer.isClosed() && streamPort > 0) {
            return streamPort;
        }
        ServerSocket ss = new ServerSocket(0, 16, InetAddress.getLoopbackAddress());
        streamServer = ss;
        streamPort = ss.getLocalPort();
        Thread accept = new Thread(() -> {
            while (!ss.isClosed()) {
                try {
                    Socket sock = ss.accept();
                    ioPool.execute(() -> serveMediaStream(sock));
                } catch (IOException e) {
                    if (!ss.isClosed()) {
                        Log.w("AirSendMedia", "stream accept failed: " + e.getMessage());
                    }
                    break;
                }
            }
        }, "airsend-media-stream-accept");
        accept.setDaemon(true);
        accept.start();
        return streamPort;
    }

    private void serveMediaStream(Socket sock) {
        try (Socket s = sock) {
            s.setSoTimeout(5000);
            s.setTcpNoDelay(true);
            InputStream sockIn = s.getInputStream();
            OutputStream sockOut = s.getOutputStream();
            byte[] tokenBuf = new byte[128];
            int len = 0;
            int b;
            while (len < tokenBuf.length && (b = sockIn.read()) != -1) {
                if (b == '\n') break;
                if (b != '\r') tokenBuf[len++] = (byte) b;
            }
            String token = new String(tokenBuf, 0, len, StandardCharsets.UTF_8).trim();
            PendingStream ps = token.isEmpty() ? null : pendingStreams.remove(token);
            if (ps == null || System.currentTimeMillis() > ps.expiresAtMs) {
                writeStreamErr(sockOut, "invalid or expired stream token");
                return;
            }
            try (InputStream in = appContext.getContentResolver().openInputStream(ps.uri)) {
                if (in == null) {
                    writeStreamErr(sockOut, "cannot open media uri");
                    return;
                }
                sockOut.write(0);
                byte[] buf = new byte[65536];
                int r;
                while ((r = in.read(buf)) > 0) {
                    sockOut.write(buf, 0, r);
                }
                sockOut.flush();
            }
        } catch (Throwable e) {
            Log.w("AirSendMedia", "stream failed: " + e.getMessage());
        }
    }

    private static void writeStreamErr(OutputStream out, String msg) {
        try {
            out.write(1);
            out.write(msg.getBytes(StandardCharsets.UTF_8));
            out.flush();
        } catch (IOException ignored) {
        }
    }

    private String randomHex16() {
        byte[] b = new byte[16];
        streamRand.nextBytes(b);
        char[] hex = new char[32];
        final char[] digits = "0123456789abcdef".toCharArray();
        for (int i = 0; i < b.length; i++) {
            int v = b[i] & 0xff;
            hex[i * 2] = digits[v >>> 4];
            hex[i * 2 + 1] = digits[v & 0x0f];
        }
        return new String(hex);
    }

    NsgoView.HostHandler openUriStreamHandler() {
        return (data, reply) -> ioPool.execute(() -> {
            try {
                if (!(data instanceof Map<?, ?> m)) {
                    reply.resolve(Map.of("ok", false, "error", "bad payload"));
                    return;
                }
                String rawUri = str(m.get("uri"));
                if (rawUri.isEmpty()) {
                    reply.resolve(Map.of("ok", false, "error", "empty uri"));
                    return;
                }
                int port = ensureStreamServer();
                long now = System.currentTimeMillis();
                pendingStreams.entrySet().removeIf(e -> now > e.getValue().expiresAtMs);
                String token = randomHex16();
                pendingStreams.put(token, new PendingStream(Uri.parse(rawUri), now + 30_000L));
                reply.resolve(Map.of("ok", true, "addr", "127.0.0.1:" + port, "token", token));
            } catch (Throwable e) {
                Log.w("AirSendMedia", "open_uri_stream failed: " + e.getMessage());
                reply.resolve(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
            }
        });
    }

    NsgoView.HostHandler exportUriHandler() {
        return (data, reply) -> ioPool.execute(() -> {
            try {
                if (!(data instanceof Map<?, ?> m)) {
                    reply.resolve(Map.of("ok", false, "error", "bad payload"));
                    return;
                }
                String rawUri = str(m.get("uri"));
                String name = str(m.get("name"));
                if (rawUri.isEmpty()) {
                    reply.resolve(Map.of("ok", false, "error", "empty uri"));
                    return;
                }
                Uri uri = Uri.parse(rawUri);
                if (name.isEmpty()) name = "photo.jpg";
                File dir = new File(appContext.getCacheDir(), "recent-export");
                dir.mkdirs();
                File dst = new File(dir, System.nanoTime() + "_" + new File(name).getName());
                boolean copied = false;
                ContentResolver resolver = appContext.getContentResolver();
                try (InputStream in = resolver.openInputStream(uri);
                        OutputStream out = new FileOutputStream(dst)) {
                    if (in == null) throw new IOException("cannot open media uri");
                    byte[] buf = new byte[65536];
                    int r;
                    while ((r = in.read(buf)) > 0) {
                        out.write(buf, 0, r);
                    }
                    copied = true;
                } finally {
                    if (!copied) dst.delete();
                }
                long captureSec = queryCaptureSeconds(resolver, uri);
                if (captureSec > 0) {
                    dst.setLastModified(captureSec * 1000L);
                }
                reply.resolve(Map.of("ok", true, "path", dst.getAbsolutePath(), "name", name));
            } catch (Exception e) {
                reply.resolve(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
            }
        });
    }

    private boolean hasPhotoReadPermission() {
        if (Build.VERSION.SDK_INT >= 34) {
            if (appContext.checkSelfPermission(Manifest.permission.READ_MEDIA_IMAGES)
                    == PackageManager.PERMISSION_GRANTED) {
                return true;
            }
            return appContext.checkSelfPermission(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED)
                    == PackageManager.PERMISSION_GRANTED;
        }
        if (Build.VERSION.SDK_INT >= 33) {
            return appContext.checkSelfPermission(Manifest.permission.READ_MEDIA_IMAGES)
                    == PackageManager.PERMISSION_GRANTED;
        }
        return appContext.checkSelfPermission(Manifest.permission.READ_EXTERNAL_STORAGE)
                == PackageManager.PERMISSION_GRANTED;
    }

    private static String str(Object v) {
        return v == null ? "" : v.toString();
    }
}
