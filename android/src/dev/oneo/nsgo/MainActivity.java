package dev.oneo.nsgo;

import android.app.Activity;
import android.content.Intent;
import android.content.res.Configuration;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.util.Log;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowManager;

/** Hosts the AirSend NSGo app and registers the accessibility fill handler. */
public final class MainActivity extends Activity {
    private NsgoView app;
    private MediaHost mediaHost;
    private String pendingFocusLink;

    @Override
    protected void onCreate(Bundle state) {
        int night = getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK;
        if (night != Configuration.UI_MODE_NIGHT_YES) {
            setTheme(android.R.style.Theme_DeviceDefault_Light_NoActionBar);
        }
        super.onCreate(state);
        Window window = getWindow();
        WindowManager.LayoutParams lp = window.getAttributes();
        lp.layoutInDisplayCutoutMode = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES;
        window.setAttributes(lp);
        window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        window.setStatusBarColor(Color.TRANSPARENT);
        window.setNavigationBarColor(Color.TRANSPARENT);
        if (Build.VERSION.SDK_INT >= 30) window.setDecorFitsSystemWindows(false);
        QuickClipActivity.releaseTempSurfaceIfActive();
        app = new NsgoView(this);
        app.setErrorListener(message -> Log.w("AirSendHost", "app failure: " + message));
        mediaHost = new MediaHost(this);
        app.handle("publish.fill", new FillHost(this));
        app.handle("media.pick", mediaHost.pickHandler());
        app.handle("media.save", mediaHost.saveHandler());
        app.handle("media.recent", mediaHost.recentHandler());
        app.handle("media.export_uri", mediaHost.exportUriHandler());
        app.handle("share.targets", new ShareTargetsHost(this));
        app.handle("bg.permissions", new BackgroundPermHost(this));
        app.attachToEngine(((AirSendApp) getApplication()).engine());
        FillBridge.setView(app);
        setContentView(app, new ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        openLink(getIntent());
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        openLink(intent);
    }

    private void openLink(Intent intent) {
        if (intent == null || app == null) return;
        String action = intent.getAction();
        if (Intent.ACTION_SEND.equals(action) || Intent.ACTION_SEND_MULTIPLE.equals(action)) {
            if (Build.VERSION.SDK_INT >= 29) {
                String scId = intent.getStringExtra(Intent.EXTRA_SHORTCUT_ID);
                if (scId != null && scId.startsWith(ShareTargetsHost.SHORTCUT_PREFIX)) {
                    String hex = scId.substring(ShareTargetsHost.SHORTCUT_PREFIX.length());
                    if (!hex.isEmpty()) {
                        app.openLink("airsend://target/" + hex);
                    }
                }
            }
            String mime = Intent.normalizeMimeType(intent.getType());
            if (mime != null) IncomingShare.receive(getApplicationContext(), app, intent, mime);
        } else if (Intent.ACTION_VIEW.equals(action) && intent.getData() != null) {
            Uri data = intent.getData();
            if ("airsend".equalsIgnoreCase(data.getScheme())
                    && "quick-clip".equalsIgnoreCase(data.getHost())
                    && !hasWindowFocus()) {
                pendingFocusLink = data.toString();
            } else {
                app.openLink(data.toString());
            }
        }
    }

    @Override
    public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus && pendingFocusLink != null && app != null) {
            String link = pendingFocusLink;
            pendingFocusLink = null;
            app.openLink(link);
        }
    }

    @Override
    protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        if (mediaHost != null && mediaHost.onActivityResult(request, result, data)) {
            return;
        }
        if (app != null) app.activityResult(request, result, data);
    }

    @Override
    public void onRequestPermissionsResult(int request, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(request, permissions, results);
        if (app != null) app.permissionResult(request, permissions, results);
    }

    @Override
    protected void onDestroy() {
        if (app != null) {
            FillBridge.clearView(app);
            app.detachFromEngine();
        }
        super.onDestroy();
    }
}
