package dev.oneo.nsgo;

import android.app.Person;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ShortcutInfo;
import android.content.pm.ShortcutManager;
import android.graphics.drawable.Icon;
import android.os.Build;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Publishes online trusted peers as Android Direct Share targets (Sharing Shortcuts)
 * so users can tap a target computer directly from the top row of the system share sheet.
 */
final class ShareTargetsHost implements NsgoView.HostHandler {
    static final String SHORTCUT_PREFIX = "airsend_peer_";
    static final String SHARE_CATEGORY = "work.onecat.airsend.category.DIRECT_SHARE";

    private final Context context;

    ShareTargetsHost(Context context) {
        this.context = context.getApplicationContext();
    }

    @Override
    public void call(Object data, NsgoView.HostReply reply) {
        try {
            ShortcutManager sm = context.getSystemService(ShortcutManager.class);
            if (sm == null) {
                reply.resolve(Map.of("ok", false));
                return;
            }
            List<ShortcutInfo> shortcuts = new ArrayList<>();
            if (data instanceof Map<?, ?> root && root.get("targets") instanceof List<?> arr) {
                int limit = Math.min(arr.size(), Math.max(1, sm.getMaxShortcutCountPerActivity()));
                limit = Math.min(limit, 4);
                Set<String> cats = new HashSet<>(Collections.singletonList(SHARE_CATEGORY));
                for (int i = 0; i < limit; i++) {
                    Object rawItem = arr.get(i);
                    if (!(rawItem instanceof Map<?, ?> item)) continue;
                    String hex = item.get("hex") instanceof String s ? s.trim() : "";
                    String alias = item.get("alias") instanceof String s ? s.trim() : "";
                    if (hex.isEmpty() || alias.isEmpty()) continue;

                    Intent intent = new Intent(context, MainActivity.class);
                    intent.setAction(Intent.ACTION_VIEW);
                    intent.setData(android.net.Uri.parse("airsend://target/" + hex));

                    ShortcutInfo.Builder builder = new ShortcutInfo.Builder(context, SHORTCUT_PREFIX + hex)
                            .setShortLabel(alias)
                            .setLongLabel(alias)
                            .setIcon(Icon.createWithResource(context, context.getApplicationInfo().icon))
                            .setCategories(cats)
                            .setIntent(intent)
                            .setRank(i);

                    if (Build.VERSION.SDK_INT >= 29) {
                        builder.setLongLived(true);
                        builder.setPerson(new Person.Builder().setName(alias).build());
                    }
                    shortcuts.add(builder.build());
                }
            }
            sm.setDynamicShortcuts(shortcuts);
            reply.resolve(Map.of("ok", true, "count", shortcuts.size()));
        } catch (Throwable t) {
            reply.resolve(Map.of("ok", false, "error", String.valueOf(t.getMessage())));
        }
    }
}
