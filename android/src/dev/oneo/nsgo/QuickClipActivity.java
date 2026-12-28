package dev.oneo.nsgo;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;
import android.view.Gravity;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowManager;
import java.lang.ref.WeakReference;
import java.security.SecureRandom;

/**
 * Zero-interruption 1x1 translucent overlay activity handling:
 * 1) Quick Settings clipboard push ("airsend://quick-clip") authenticated via an in-process token,
 *    acquiring foreground window focus just long enough (~140ms) for Android 10+ ClipboardManager access.
 * 2) System-wide text selection toolbar action (Intent.ACTION_PROCESS_TEXT -> "airsend://send-text?text=...").
 */
public final class QuickClipActivity extends Activity {
    private static final String TAG = "AirSendQuickClip";
    static final String ACTION_QUICK_CLIP = "work.onecat.airsend.action.QUICK_CLIP";
    static final String EXTRA_TOKEN = "work.onecat.airsend.extra.QUICK_CLIP_TOKEN";

    private static final long FOCUS_HOLD_WARM_MS = 420L;
    private static final long FOCUS_HOLD_ATTACH_MS = 520L;
    private static final long FOCUS_HOLD_COLD_MS = 650L;
    private static final long SAFETY_TIMEOUT_MS = 1800L;

    private static final String AUTH_TOKEN = generateProcessToken();
    private static volatile WeakReference<QuickClipActivity> activeTempOwner;

    private final Handler handler = new Handler(Looper.getMainLooper());
    private final Runnable finishRunnable = this::finishSilent;

    private NsgoView tempView;
    private String pendingFocusLink;
    private boolean coldEngine;
    private boolean focusDispatched;

    private static String generateProcessToken() {
        byte[] bytes = new byte[16];
        new SecureRandom().nextBytes(bytes);
        StringBuilder sb = new StringBuilder(32);
        for (byte b : bytes) {
            sb.append(Character.forDigit((b >> 4) & 0xF, 16));
            sb.append(Character.forDigit(b & 0xF, 16));
        }
        return sb.toString();
    }

    static Intent newQuickClipIntent(Context context) {
        Intent intent = new Intent(context, QuickClipActivity.class);
        intent.setAction(ACTION_QUICK_CLIP);
        intent.putExtra(EXTRA_TOKEN, AUTH_TOKEN);
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK
                | Intent.FLAG_ACTIVITY_SINGLE_TOP
                | Intent.FLAG_ACTIVITY_NO_ANIMATION
                | Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS);
        return intent;
    }

    /**
     * Releases any temporary surface 0 owned by QuickClipActivity before MainActivity attaches.
     */
    static void releaseTempSurfaceIfActive() {
        WeakReference<QuickClipActivity> ref = activeTempOwner;
        QuickClipActivity active = ref != null ? ref.get() : null;
        if (active != null) {
            active.finishSilent();
        }
    }

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        configureZeroTransition();
        super.onCreate(savedInstanceState);
        configureInvisibleWindow();

        if (savedInstanceState != null) {
            finishSilent();
            return;
        }
        handleIncomingIntent(getIntent());
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        if (intent != null) {
            handleIncomingIntent(intent);
        }
    }

    private void handleIncomingIntent(Intent intent) {
        if (intent == null) {
            finishSilent();
            return;
        }
        String action = intent.getAction();
        if (Intent.ACTION_PROCESS_TEXT.equals(action)) {
            setResult(Activity.RESULT_CANCELED);
            CharSequence raw = intent.getCharSequenceExtra(Intent.EXTRA_PROCESS_TEXT);
            String text = raw != null ? raw.toString() : "";
            if (text.trim().isEmpty()) {
                finishSilent();
                return;
            }
            dispatchProcessText("airsend://send-text?text=" + Uri.encode(text));
            return;
        }
        if (ACTION_QUICK_CLIP.equals(action) && AUTH_TOKEN.equals(intent.getStringExtra(EXTRA_TOKEN))) {
            armQuickClipOnFocus("airsend://quick-clip");
            return;
        }
        finishSilent();
    }

    private void dispatchProcessText(String link) {
        try {
            NsgoEngine engine = currentEngine();
            if (engine == null) {
                finishSilent();
                return;
            }
            NsgoView liveView = FillBridge.getView();
            if (liveView != null && engine.isAlive()) {
                liveView.openLink(link);
                finishSilent();
                return;
            }
            forwardLinkToMainActivity(link);
            finishSilent();
        } catch (Throwable t) {
            Log.w(TAG, "process-text dispatch failed", t);
            finishSilent();
        }
    }

    private void forwardLinkToMainActivity(String link) {
        Intent main = new Intent(this, MainActivity.class);
        main.setAction(Intent.ACTION_VIEW);
        main.setData(Uri.parse(link));
        main.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP);
        startActivity(main);
    }

    private void armQuickClipOnFocus(String link) {
        try {
            NsgoEngine engine = currentEngine();
            if (engine == null) {
                finishSilent();
                return;
            }
            NsgoView liveView = FillBridge.getView();
            if (liveView == null || !engine.isAlive()) {
                forwardLinkToMainActivity(link);
                finishSilent();
                return;
            }
            pendingFocusLink = link;
            focusDispatched = false;
            scheduleFinish(SAFETY_TIMEOUT_MS);
            if (hasWindowFocus()) {
                dispatchFocusedQuickClip();
            }
        } catch (Throwable t) {
            Log.w(TAG, "quick-clip setup failed", t);
            finishSilent();
        }
    }

    @Override
    public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        if (hasFocus && !focusDispatched && pendingFocusLink != null) {
            dispatchFocusedQuickClip();
        }
    }

    private void dispatchFocusedQuickClip() {
        String link = pendingFocusLink;
        if (link == null || focusDispatched) return;
        focusDispatched = true;
        pendingFocusLink = null;
        try {
            NsgoView target = FillBridge.getView();
            long holdMs = FOCUS_HOLD_WARM_MS;
            if (target == null) {
                target = tempView;
                holdMs = coldEngine ? FOCUS_HOLD_COLD_MS : FOCUS_HOLD_ATTACH_MS;
            }
            if (target == null) {
                finishSilent();
                return;
            }
            target.openLink(link);
            scheduleFinish(holdMs);
        } catch (Throwable t) {
            Log.w(TAG, "quick-clip dispatch failed", t);
            finishSilent();
        }
    }

    private NsgoEngine currentEngine() {
        if (!(getApplication() instanceof AirSendApp app)) return null;
        return app.engine();
    }

    private NsgoView ensureTempView(NsgoEngine engine) {
        if (tempView != null) return tempView;
        if (engine.hasSurface(0)) {
            return FillBridge.getView();
        }
        coldEngine = !engine.isAlive();
        NsgoView view = new NsgoView(this);
        view.setAlpha(0f);
        view.setErrorListener(msg -> Log.w(TAG, "view failure: " + msg));
        MediaHost mediaHost = new MediaHost(getApplicationContext());
        view.handle("media.save", mediaHost.saveHandler());
        view.handle("media.recent", mediaHost.recentHandler());
        view.handle("media.export_uri", mediaHost.exportUriHandler());
        view.handle("share.targets", new ShareTargetsHost(getApplicationContext()));
        view.attachToEngine(engine);
        tempView = view;
        activeTempOwner = new WeakReference<>(this);
        setContentView(view, new ViewGroup.LayoutParams(1, 1));
        return view;
    }

    private void detachTempView() {
        NsgoView view = tempView;
        if (view != null) {
            tempView = null;
            WeakReference<QuickClipActivity> ref = activeTempOwner;
            if (ref != null && ref.get() == this) {
                activeTempOwner = null;
            }
            try {
                view.detachFromEngine();
            } catch (Throwable t) {
                Log.w(TAG, "temp view detach failed", t);
            }
        }
    }

    private void scheduleFinish(long delayMs) {
        handler.removeCallbacks(finishRunnable);
        handler.postDelayed(finishRunnable, delayMs);
    }

    private void configureInvisibleWindow() {
        Window window = getWindow();
        if (window == null) return;
        window.clearFlags(WindowManager.LayoutParams.FLAG_DIM_BEHIND);
        WindowManager.LayoutParams lp = window.getAttributes();
        lp.width = 1;
        lp.height = 1;
        lp.gravity = Gravity.TOP | Gravity.START;
        lp.dimAmount = 0f;
        lp.windowAnimations = 0;
        lp.flags |= WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL
                | WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS;
        window.setAttributes(lp);
    }

    private void configureZeroTransition() {
        if (Build.VERSION.SDK_INT >= 34) {
            overrideActivityTransition(OVERRIDE_TRANSITION_OPEN, 0, 0);
            overrideActivityTransition(OVERRIDE_TRANSITION_CLOSE, 0, 0);
        } else {
            suppressPendingTransition();
        }
    }

    @SuppressWarnings("deprecation")
    private void suppressPendingTransition() {
        overridePendingTransition(0, 0);
    }

    private void finishSilent() {
        handler.removeCallbacks(finishRunnable);
        pendingFocusLink = null;
        detachTempView();
        if (!isFinishing()) {
            finish();
            if (Build.VERSION.SDK_INT < 34) {
                suppressPendingTransition();
            }
        }
    }

    @Override
    protected void onDestroy() {
        handler.removeCallbacks(finishRunnable);
        detachTempView();
        super.onDestroy();
    }
}
