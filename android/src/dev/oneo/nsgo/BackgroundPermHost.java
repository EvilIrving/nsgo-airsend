package dev.oneo.nsgo;

import android.app.Activity;
import android.app.ActivityManager;
import android.app.NotificationManager;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Build;
import android.os.PowerManager;
import android.provider.Settings;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import java.util.function.Supplier;

/**
 * Checks and opens Android background execution, notification, and battery optimization settings
 * (unrestricted battery / ignore Doze, OEM autostart & high-power background management,
 * notification channels, and app details) using Application context so status queries work in background.
 */
final class BackgroundPermHost implements NsgoView.HostHandler {
    private final Supplier<Activity> activitySupplier;
    private final Context appContext;

    BackgroundPermHost(Supplier<Activity> activitySupplier, Context context) {
        this.activitySupplier = activitySupplier;
        this.appContext = context.getApplicationContext();
    }

    private Context starterContext() {
        Activity act = activitySupplier != null ? activitySupplier.get() : null;
        return act != null ? act : appContext;
    }

    @Override
    public void call(Object data, NsgoView.HostReply reply) {
        String action = "status";
        if (data instanceof Map<?, ?> m && m.get("action") instanceof String s && !s.trim().isEmpty()) {
            action = s.trim().toLowerCase(Locale.ROOT);
        }
        try {
            switch (action) {
                case "status":
                    reply.resolve(queryStatus());
                    return;
                case "request_battery":
                    reply.resolve(Map.of("ok", requestIgnoreBatteryOptimizations()));
                    return;
                case "open_autostart":
                    reply.resolve(Map.of("ok", openBackgroundAutostartSettings()));
                    return;
                case "open_notifications":
                    reply.resolve(Map.of("ok", openNotificationSettings()));
                    return;
                case "open_app_settings":
                    reply.resolve(Map.of("ok", openAppDetailsSettings()));
                    return;
                default:
                    reply.resolve(Map.of("ok", false, "error", "unknown action"));
            }
        } catch (Throwable t) {
            reply.resolve(Map.of("ok", false, "error", String.valueOf(t.getMessage())));
        }
    }

    private Map<String, Object> queryStatus() {
        Map<String, Object> out = new HashMap<>();
        String pkg = appContext.getPackageName();
        boolean ignoringBattery = true;
        PowerManager pm = appContext.getSystemService(PowerManager.class);
        if (pm != null) {
            ignoringBattery = pm.isIgnoringBatteryOptimizations(pkg);
        }
        boolean bgRestricted = false;
        ActivityManager am = appContext.getSystemService(ActivityManager.class);
        if (am != null && Build.VERSION.SDK_INT >= 28) {
            bgRestricted = am.isBackgroundRestricted();
        }
        boolean notifEnabled = true;
        NotificationManager nm = appContext.getSystemService(NotificationManager.class);
        if (nm != null) {
            notifEnabled = nm.areNotificationsEnabled();
        }
        boolean canOverlay = Settings.canDrawOverlays(appContext);

        out.put("ok", true);
        out.put("ignoringBatteryOptimizations", ignoringBattery);
        out.put("backgroundRestricted", bgRestricted);
        out.put("notificationsEnabled", notifEnabled);
        out.put("canDrawOverlays", canOverlay);
        out.put("manufacturer", Build.MANUFACTURER != null ? Build.MANUFACTURER : "");
        return out;
    }

    private boolean openNotificationSettings() {
        String pkg = appContext.getPackageName();
        Intent intent = new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS);
        intent.putExtra(Settings.EXTRA_APP_PACKAGE, pkg);
        if (tryStart(intent)) {
            return true;
        }
        return openAppDetailsSettings();
    }

    private boolean requestIgnoreBatteryOptimizations() {
        String pkg = appContext.getPackageName();
        PowerManager pm = appContext.getSystemService(PowerManager.class);
        if (pm != null && !pm.isIgnoringBatteryOptimizations(pkg)) {
            Intent direct = new Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS);
            direct.setData(Uri.parse("package:" + pkg));
            if (tryStart(direct)) {
                return true;
            }
        }
        Intent listIntent = new Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS);
        if (tryStart(listIntent)) {
            return true;
        }
        return openAppDetailsSettings();
    }

    private boolean openBackgroundAutostartSettings() {
        String mfr = Build.MANUFACTURER != null ? Build.MANUFACTURER.toLowerCase(Locale.ROOT) : "";
        String[][] candidates;
        if (mfr.contains("vivo") || mfr.contains("iqoo")) {
            candidates = new String[][] {
                {"com.iqoo.powersaving", "com.iqoo.powersaving.PowerSavingManagerActivity"},
                {"com.vivo.permissionmanager", "com.vivo.permissionmanager.activity.BgStartUpManagerActivity"},
                {"com.vivo.abe", "com.vivo.applicationbehaviorengine.ui.ExcessivePowerManagerActivity"},
            };
        } else if (mfr.contains("xiaomi") || mfr.contains("redmi") || mfr.contains("poco")) {
            candidates = new String[][] {
                {"com.miui.securitycenter", "com.miui.permcenter.autostart.AutoStartManagementActivity"},
                {"com.miui.powerkeeper", "com.miui.powerkeeper.ui.HiddenAppsConfigActivity"},
            };
        } else if (mfr.contains("oppo") || mfr.contains("oneplus") || mfr.contains("realme")) {
            candidates = new String[][] {
                {"com.oplus.battery", "com.oplus.powermanager.fuelgaue.PowerUsageModelActivity"},
                {"com.coloros.safecenter", "com.coloros.safecenter.permission.startup.StartupAppListActivity"},
                {"com.coloros.oppoguardelf", "com.coloros.powermanager.fuelgaue.PowerUsageModelActivity"},
            };
        } else if (mfr.contains("huawei") || mfr.contains("honor")) {
            candidates = new String[][] {
                {"com.huawei.systemmanager", "com.huawei.systemmanager.startupmgr.ui.StartupNormalAppListActivity"},
                {"com.huawei.systemmanager", "com.huawei.systemmanager.optimize.process.ProtectActivity"},
            };
        } else if (mfr.contains("samsung")) {
            candidates = new String[][] {
                {"com.samsung.android.lool", "com.samsung.android.sm.battery.ui.BatteryActivity"},
                {"com.samsung.android.sm", "com.samsung.android.sm.ui.battery.BatteryActivity"},
            };
        } else {
            candidates = new String[0][0];
        }

        for (String[] pair : candidates) {
            Intent intent = new Intent();
            intent.setComponent(new ComponentName(pair[0], pair[1]));
            if (tryStart(intent)) {
                return true;
            }
        }
        return openAppDetailsSettings();
    }

    private boolean openAppDetailsSettings() {
        Intent intent = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS);
        intent.setData(Uri.parse("package:" + appContext.getPackageName()));
        return tryStart(intent);
    }

    private boolean tryStart(Intent intent) {
        try {
            PackageManager pm = appContext.getPackageManager();
            if (pm != null && intent.resolveActivity(pm) == null) {
                return false;
            }
            intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
            starterContext().startActivity(intent);
            return true;
        } catch (Throwable ignored) {
            return false;
        }
    }
}
