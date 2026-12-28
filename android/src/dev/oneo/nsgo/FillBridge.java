package dev.oneo.nsgo;

import android.os.Handler;
import android.os.Looper;
import dev.oneo.nsgo.NsgoView;
import java.lang.ref.WeakReference;
import java.util.Map;

/** Lets the accessibility service send results back to the Go app. */
public final class FillBridge {
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static volatile WeakReference<NsgoView> viewRef;

    private FillBridge() {}

    static void setView(NsgoView view) {
        viewRef = new WeakReference<>(view);
    }

    static NsgoView getView() {
        WeakReference<NsgoView> ref = viewRef;
        return ref != null ? ref.get() : null;
    }

    static void clearView(NsgoView view) {
        WeakReference<NsgoView> ref = viewRef;
        NsgoView cur = ref != null ? ref.get() : null;
        if (cur == view) viewRef = null;
    }

    static void send(String name, Map<String, ?> payload) {
        MAIN.post(() -> {
            NsgoView view = getView();
            if (view != null) view.send(name, payload);
        });
    }
}
