package dev.oneo.nsgo;

import android.app.Activity;
import android.content.ClipData;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import java.io.File;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.function.Supplier;

/** Host handler for "publish.fill": opens the target app and arms the accessibility fill. */
final class FillHost implements NsgoView.HostHandler {
    private final Supplier<Activity> activitySupplier;
    private final Context appContext;

    FillHost(Supplier<Activity> activitySupplier, Context context) {
        this.activitySupplier = activitySupplier;
        this.appContext = context.getApplicationContext();
    }

    private Context starterContext() {
        Activity act = activitySupplier != null ? activitySupplier.get() : null;
        return act != null ? act : appContext;
    }

    @Override
    public void call(Object data, NsgoView.HostReply reply) {
        if (!(data instanceof Map<?, ?> map)) {
            reply.resolve(Map.of("accepted", false, "reason", "bad payload"));
            return;
        }
        if (!AirSendA11yService.isConnected()) {
            reply.resolve(Map.of("accepted", false, "reason", "a11y_disabled"));
            return;
        }
        String draftId = str(map.get("draftId"));
        String target = str(map.get("target"));
        String pkg = str(map.get("pkg"));
        String title = str(map.get("title"));
        String body = str(map.get("body"));
        List<String> tags = new ArrayList<>();
        if (map.get("tags") instanceof List<?> list) {
            for (Object t : list) if (t != null) tags.add(t.toString());
        }
        Map<?, ?> rules = map.get("rules") instanceof Map<?, ?> r ? r : Map.of();
        List<File> files = new ArrayList<>();
        if (map.get("files") instanceof List<?> list) {
            for (Object p : list) {
                if (p != null) files.add(new File(p.toString()));
            }
        }
        if (files.isEmpty() && ("douyin".equals(target) || "wechat_timeline".equals(target) || "ig".equals(target))) {
            reply.resolve(Map.of("accepted", false, "reason", "media_required_for_direct_fill"));
            return;
        }

        FillJob job = new FillJob(draftId, target, pkg, title, body, tags, rules);
        FillJobStore.set(job);
        try {
            launch(job, pkg, title, str(map.get("text")), files);
        } catch (Exception e) {
            FillJobStore.clear(job);
            reply.resolve(Map.of("accepted", false, "reason", String.valueOf(e.getMessage())));
            return;
        }
        reply.resolve(Map.of("accepted", true));
    }

    private void launch(FillJob job, String pkg, String title, String text, List<File> files) throws java.io.IOException {
        Intent intent;
        List<Uri> uris = new ArrayList<>();
        if (!files.isEmpty()) {
            boolean multiple = files.size() > 1;
            intent = new Intent(multiple ? Intent.ACTION_SEND_MULTIPLE : Intent.ACTION_SEND);
            intent.setPackage(pkg);
            intent.setType(combinedMimeOf(files));
            ClipData clip = null;
            if (multiple) {
                for (File f : files) uris.add(contentUri(f));
                intent.putParcelableArrayListExtra(Intent.EXTRA_STREAM, new ArrayList<>(uris));
                for (int i = 0; i < files.size(); i++) {
                    Uri u = uris.get(i);
                    if (clip == null) clip = new ClipData(files.get(i).getName(), new String[] {mimeOf(files.get(i))}, new ClipData.Item(u));
                    else clip.addItem(new ClipData.Item(u));
                }
            } else {
                Uri u = contentUri(files.get(0));
                uris.add(u);
                intent.putExtra(Intent.EXTRA_STREAM, u);
                clip = new ClipData(files.get(0).getName(), new String[] {mimeOf(files.get(0))}, new ClipData.Item(u));
            }
            if (clip != null) intent.setClipData(clip);
            intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
            for (Uri u : uris) {
                appContext.grantUriPermission(pkg, u, Intent.FLAG_GRANT_READ_URI_PERMISSION);
            }
        } else if ("xhs".equals(job.target)) {
            intent = new Intent(Intent.ACTION_VIEW, Uri.parse("xhsdiscover://post"));
            intent.setPackage(pkg);
        } else {
            intent = new Intent(Intent.ACTION_SEND);
            intent.setPackage(pkg);
            intent.setType("text/plain");
        }
        // Only omit EXTRA_TEXT on xhs where accessibility fills both title & body cleanly without duplicating EXTRA_TEXT.
        if (!"xhs".equals(job.target)) {
            if (!text.isEmpty()) intent.putExtra(Intent.EXTRA_TEXT, text);
            if (!title.isEmpty()) intent.putExtra(Intent.EXTRA_SUBJECT, title);
        }
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        starterContext().startActivity(intent);
    }

    private Uri contentUri(File f) throws java.io.IOException {
        return FileProvider.uri(appContext, f, f.getName(), mimeOf(f));
    }

    private static String combinedMimeOf(List<File> files) {
        boolean hasImg = false;
        boolean hasVid = false;
        for (File f : files) {
            String m = mimeOf(f);
            if (m.startsWith("image/")) hasImg = true;
            else if (m.startsWith("video/")) hasVid = true;
            else return "*/*";
        }
        if (hasImg && hasVid) return "*/*";
        if (files.size() == 1) return mimeOf(files.get(0));
        if (hasVid) return "video/*";
        if (hasImg) return "image/*";
        return "*/*";
    }

    private static String mimeOf(File f) {
        String n = f.getName().toLowerCase(Locale.ROOT);
        if (n.endsWith(".jpg") || n.endsWith(".jpeg")) return "image/jpeg";
        if (n.endsWith(".png")) return "image/png";
        if (n.endsWith(".webp")) return "image/webp";
        if (n.endsWith(".gif")) return "image/gif";
        if (n.endsWith(".heic") || n.endsWith(".heif")) return "image/heic";
        if (n.endsWith(".mp4")) return "video/mp4";
        if (n.endsWith(".mov")) return "video/quicktime";
        return "application/octet-stream";
    }

    private static String str(Object v) {
        return v == null ? "" : v.toString();
    }
}
