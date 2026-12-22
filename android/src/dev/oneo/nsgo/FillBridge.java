package dev.oneo.nsgo;

import android.os.Handler;
import android.os.Looper;
import dev.oneo.nsgo.NsgoView;
import java.lang.ref.WeakReference;
import java.util.Map;

/** Lets the accessibility service send results back to the Go app. */
public final class FillBridge {
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static WeakReference<NsgoView> viewRef;

    private FillBridge() {}

    static void setView(NsgoView view) {
        viewRef = new WeakReference<>(view);
    }

    static void clearView(NsgoView view) {
        NsgoView cur = viewRef != null ? viewRef.get() : null;
        if (cur == view) viewRef = null;
    }

    static void send(String name, Map<String, ?> payload) {
        MAIN.post(() -> {
            NsgoView view = viewRef != null ? viewRef.get() : null;
            if (view != null) view.send(name, payload);
        });
    }
}
