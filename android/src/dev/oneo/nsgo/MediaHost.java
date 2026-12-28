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
import android.net.Uri;
import android.os.Build;
import android.os.Environment;
import android.os.ext.SdkExtensions;
import android.provider.MediaStore;
import android.provider.OpenableColumns;
import android.util.Size;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/**
 * Host media bridge for Android:
 * - "media.pick": opens the system Photo & Video Picker (images, GIFs, Motion Photos, videos) with multi-select.
 * - "media.save": saves received images or videos into MediaStore (Pictures / Movies).
 */
final class MediaHost {
    static final int REQ_PICK_MEDIA = 0x4153;

    private final Activity activity;
    private final Context appContext;
    private NsgoView.HostReply pendingPickReply;

    MediaHost(Activity activity) {
        this.activity = activity;
        this.appContext = activity.getApplicationContext();
    }

    MediaHost(Context context) {
        this.activity = context instanceof Activity a ? a : null;
        this.appContext = context.getApplicationContext();
    }

    NsgoView.HostHandler pickHandler() {
        return (data, reply) -> {
            if (pendingPickReply != null) {
                pendingPickReply.resolve(Map.of("ok", false, "canceled", true));
                pendingPickReply = null;
            }
            int limit = 100;
            if (data instanceof Map<?, ?> m && m.get("limit") instanceof Number n && n.intValue() > 0) {
                limit = n.intValue();
            }
            Intent intent;
            boolean photoPicker = Build.VERSION.SDK_INT >= 33
                    || (Build.VERSION.SDK_INT >= 30
                            && SdkExtensions.getExtensionVersion(Build.VERSION_CODES.R) >= 2);
            if (photoPicker) {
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
        File base = new File(appContext.getCacheDir(), "airsend-picked");
        if (!base.isDirectory() && !base.mkdirs()) {
            throw new IOException("cannot create cache dir");
        }
        File batchDir = Files.createTempDirectory(base.toPath(), "batch-").toFile();
        List<Map<String, Object>> out = new ArrayList<>(uris.size());
        byte[] buf = new byte[65536];
        boolean ok = false;
        try {
            for (int i = 0; i < uris.size(); i++) {
                Uri u = uris.get(i);
                String name = queryDisplayName(resolver, u, i);
                String mime = resolver.getType(u);
                if (mime == null) mime = "";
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
                out.add(Map.of(
                        "path", dst.getAbsolutePath(),
                        "name", name,
                        "mime", mime,
                        "size", dst.length()));
            }
            ok = true;
            return out;
        } finally {
            if (!ok || out.isEmpty()) {
                File[] children = batchDir.listFiles();
                if (children != null) {
                    for (File f : children) f.delete();
                }
                batchDir.delete();
            }
        }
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
        return (data, reply) -> new Thread(() -> {
            try {
                if (!hasPhotoReadPermission()) {
                    reply.resolve(Map.of("ok", true, "items", List.of()));
                    return;
                }
                int limit = 10;
                if (data instanceof Map<?, ?> m && m.get("limit") instanceof Number n && n.intValue() > 0) {
                    limit = Math.min(n.intValue(), 16);
                }
                File thumbDir = new File(appContext.getCacheDir(), "recent-thumbs");
                thumbDir.mkdirs();
                List<Map<String, Object>> out = new ArrayList<>();
                ContentResolver resolver = appContext.getContentResolver();
                String[] proj = new String[] {
                    MediaStore.Images.Media._ID,
                    MediaStore.Images.Media.DISPLAY_NAME
                };
                try (Cursor c = resolver.query(
                        MediaStore.Images.Media.EXTERNAL_CONTENT_URI,
                        proj,
                        null,
                        null,
                        MediaStore.Images.Media.DATE_ADDED + " DESC")) {
                    if (c != null) {
                        int idCol = c.getColumnIndexOrThrow(MediaStore.Images.Media._ID);
                        int nameCol = c.getColumnIndex(MediaStore.Images.Media.DISPLAY_NAME);
                        while (c.moveToNext() && out.size() < limit) {
                            long id = c.getLong(idCol);
                            String name = nameCol >= 0 ? c.getString(nameCol) : ("IMG_" + id + ".jpg");
                            if (name == null || name.isEmpty()) name = "IMG_" + id + ".jpg";
                            Uri contentUri = ContentUris.withAppendedId(
                                    MediaStore.Images.Media.EXTERNAL_CONTENT_URI, id);
                            File dst = new File(thumbDir, "t_" + id + ".jpg");
                            if (!dst.exists() || dst.length() == 0) {
                                Bitmap bmp = null;
                                if (Build.VERSION.SDK_INT >= 29) {
                                    try {
                                        bmp = resolver.loadThumbnail(contentUri, new Size(180, 180), null);
                                    } catch (Exception ignored) {
                                    }
                                }
                                if (bmp == null) continue;
                                try (FileOutputStream fos = new FileOutputStream(dst)) {
                                    bmp.compress(Bitmap.CompressFormat.JPEG, 78, fos);
                                } finally {
                                    bmp.recycle();
                                }
                            }
                            out.add(Map.of(
                                    "id", String.valueOf(id),
                                    "uri", contentUri.toString(),
                                    "thumbPath", dst.getAbsolutePath(),
                                    "name", name));
                        }
                    }
                }
                reply.resolve(Map.of("ok", true, "items", out));
            } catch (Exception e) {
                reply.resolve(Map.of("ok", false, "items", List.of(), "error", String.valueOf(e.getMessage())));
            }
        }, "airsend-recent-photos").start();
    }

    NsgoView.HostHandler exportUriHandler() {
        return (data, reply) -> new Thread(() -> {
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
                try (InputStream in = appContext.getContentResolver().openInputStream(uri);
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
                reply.resolve(Map.of("ok", true, "path", dst.getAbsolutePath(), "name", name));
            } catch (Exception e) {
                reply.resolve(Map.of("ok", false, "error", String.valueOf(e.getMessage())));
            }
        }, "airsend-export-uri").start();
    }

    private boolean hasPhotoReadPermission() {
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
