package dev.oneo.nsgo;

import android.app.Activity;
import android.content.Intent;
import android.content.MutableContextWrapper;
import android.content.res.Configuration;
import android.graphics.Color;
import android.graphics.Insets;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.util.Log;
import android.view.ContextThemeWrapper;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowInsets;
import android.view.WindowInsetsAnimation;
import android.view.WindowManager;
import android.widget.FrameLayout;
import java.lang.ref.WeakReference;
import java.util.List;

/** Hosts the AirSend NSGo app while preserving off-screen background host services when closed. */
public final class MainActivity extends Activity {
    private static volatile WeakReference<MainActivity> activeActivityRef;
    private static NsgoView keptView;
    private static MediaHost sharedMediaHost;

    private NsgoView app;
    private MediaHost mediaHost;
    private String pendingFocusLink;
    private int theme = android.R.style.Theme_DeviceDefault_NoActionBar;

    static Activity currentActivity() {
        WeakReference<MainActivity> ref = activeActivityRef;
        return ref != null ? ref.get() : null;
    }

    static synchronized MediaHost ensureMediaHost(AirSendApp app) {
        if (sharedMediaHost == null) {
            sharedMediaHost = new MediaHost(MainActivity::currentActivity, app.getApplicationContext());
        }
        return sharedMediaHost;
    }

    @Override
    protected void onCreate(Bundle state) {
        activeActivityRef = new WeakReference<>(this);
        int night = getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK;
        if (night != Configuration.UI_MODE_NIGHT_YES) {
            theme = android.R.style.Theme_DeviceDefault_Light_NoActionBar;
            setTheme(theme);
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
        AirSendApp airApp = (AirSendApp) getApplication();
        airApp.setMulticastLockHeld(true);
        mediaHost = ensureMediaHost(airApp);

        NsgoView again = keptView;
        keptView = null;
        if (again != null && again.keptOffScreen()) {
            if (again.getContext() instanceof MutableContextWrapper mcw) {
                mcw.setBaseContext(this);
            }
            app = again;
            app.showAgain();
        } else {
            if (again != null) {
                try {
                    again.detachFromEngine();
                } catch (Throwable ignored) {
                }
            }
            app = new NsgoView(new MutableContextWrapper(this));
            app.setErrorListener(message -> Log.w("AirSendHost", "app failure: " + message));
            AirSendApp.attachHostHandlers(app, airApp, mediaHost);
            app.attachToEngine(airApp.engine());
        }

        FillBridge.setView(app);
        if (app.getParent() instanceof ViewGroup parent) {
            parent.removeView(app);
        }
        if (Build.VERSION.SDK_INT >= 30) {
            FrameLayout hostFrame = createImeSyncedHostFrame(app);
            setContentView(hostFrame, new ViewGroup.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        } else {
            setContentView(app, new ViewGroup.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        }

        Intent intent = getIntent();
        if (intent != null && !isShareAction(intent.getAction())) {
            openNotification(intent);
        }
        openLink(intent);
    }

    @Override
    protected void onResume() {
        super.onResume();
        activeActivityRef = new WeakReference<>(this);
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        if (intent != null && app != null && !isShareAction(intent.getAction())) {
            openNotification(intent);
        }
        openLink(intent);
    }

    private FrameLayout createImeSyncedHostFrame(NsgoView target) {
        FrameLayout frame = new FrameLayout(this);
        frame.addView(target, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        if (Build.VERSION.SDK_INT >= 30) {
            final int[] state = new int[2]; // [0] = activeImeAnims, [1] = currentImeBottomPx
            frame.setOnApplyWindowInsetsListener((v, insets) -> {
                if (state[0] > 0) {
                    // Android dispatches the final target IME inset (e.g. 0 on dismiss) before the
                    // WindowInsetsAnimation begins drawing frames. Return the live IME height so
                    // ViewGroup dispatches held insets to NsgoView and never drops behind the keyboard.
                    return new WindowInsets.Builder(insets)
                            .setInsets(WindowInsets.Type.ime(), Insets.of(0, 0, 0, state[1]))
                            .build();
                }
                state[1] = insets.getInsets(WindowInsets.Type.ime()).bottom;
                return insets;
            });
            frame.setWindowInsetsAnimationCallback(new WindowInsetsAnimation.Callback(
                    WindowInsetsAnimation.Callback.DISPATCH_MODE_STOP) {
                @Override
                public void onPrepare(WindowInsetsAnimation animation) {
                    if ((animation.getTypeMask() & WindowInsets.Type.ime()) != 0) {
                        state[0]++;
                    }
                }

                @Override
                public WindowInsets onProgress(WindowInsets insets, List<WindowInsetsAnimation> running) {
                    boolean hasIme = false;
                    for (int i = 0; i < running.size(); i++) {
                        if ((running.get(i).getTypeMask() & WindowInsets.Type.ime()) != 0) {
                            hasIme = true;
                            break;
                        }
                    }
                    if (hasIme) {
                        state[1] = insets.getInsets(WindowInsets.Type.ime()).bottom;
                        target.dispatchApplyWindowInsets(insets);
                        target.environment();
                    }
                    return insets;
                }

                @Override
                public void onEnd(WindowInsetsAnimation animation) {
                    if ((animation.getTypeMask() & WindowInsets.Type.ime()) == 0) {
                        return;
                    }
                    state[0] = Math.max(0, state[0] - 1);
                    if (state[0] == 0) {
                        WindowInsets root = frame.getRootWindowInsets();
                        if (root != null) {
                            state[1] = root.getInsets(WindowInsets.Type.ime()).bottom;
                            target.dispatchApplyWindowInsets(root);
                            target.environment();
                        }
                    }
                }
            });
        }
        return frame;
    }

    private void openNotification(Intent intent) {
        if (app == null || intent == null) return;
        String notifId = intent.getStringExtra(Notifications.EXTRA);
        if (notifId != null && !notifId.isEmpty()) {
            app.notificationPressed(notifId);
        }
        app.liveActionPressed(intent);
    }

    private static boolean isShareAction(String action) {
        return Intent.ACTION_SEND.equals(action) || Intent.ACTION_SEND_MULTIPLE.equals(action);
    }

    private void openLink(Intent intent) {
        if (intent == null || app == null) return;
        String action = intent.getAction();
        if (isShareAction(action)) {
            if (Build.VERSION.SDK_INT >= 29) {
                String scId = intent.getStringExtra(Intent.EXTRA_SHORTCUT_ID);
                if (scId != null && scId.startsWith(ShareTargetsHost.SHORTCUT_PREFIX)) {
                    String hex = scId.substring(ShareTargetsHost.SHORTCUT_PREFIX.length());
                    if (!hex.isEmpty()) {
                        app.openLink("airsend://direct-target/" + hex);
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
    @SuppressWarnings("deprecation")
    public void onBackPressed() {
        if (app != null && app.back()) {
            return;
        }
        super.onBackPressed();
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
        if (mediaHost != null && mediaHost.onRequestPermissionsResult(request, permissions, results)) {
            return;
        }
        if (app != null) app.permissionResult(request, permissions, results);
    }

    @Override
    protected void onDestroy() {
        WeakReference<MainActivity> ref = activeActivityRef;
        if (ref != null && ref.get() == this) {
            activeActivityRef = null;
        }
        if (app != null) {
            if ((isChangingConfigurations() && app.keepForRelaunch()) || app.keepOffScreen()) {
                if (app.getParent() instanceof ViewGroup parent) {
                    parent.removeView(app);
                }
                if (app.getContext() instanceof MutableContextWrapper mcw) {
                    mcw.setBaseContext(new ContextThemeWrapper(getApplicationContext(), theme));
                }
                keptView = app;
            } else {
                FillBridge.clearView(app);
                app.detachFromEngine();
            }
        }
        super.onDestroy();
    }
}
