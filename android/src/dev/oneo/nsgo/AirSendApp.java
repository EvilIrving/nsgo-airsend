package dev.oneo.nsgo;

import android.app.Application;
import android.content.Context;
import android.net.wifi.WifiManager;
import java.util.Map;

/** Keeps the NSGo engine and Wi-Fi multicast discovery lock alive at process scope. */
public final class AirSendApp extends Application {
    private NsgoEngine engine;
    private WifiManager.MulticastLock multicastLock;

    @Override
    public void onCreate() {
        super.onCreate();
        engine = new NsgoEngine(this);
        setMulticastLockHeld(true);
    }

    public synchronized NsgoEngine engine() {
        if (engine == null || (!engine.isAlive() && !engine.canStart())) {
            engine = new NsgoEngine(this);
        }
        return engine;
    }

    public synchronized void setMulticastLockHeld(boolean hold) {
        try {
            if (hold) {
                if (multicastLock == null) {
                    WifiManager wm = (WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE);
                    if (wm != null) {
                        multicastLock = wm.createMulticastLock("airsend-airpipe-udp");
                        multicastLock.setReferenceCounted(false);
                    }
                }
                if (multicastLock != null && !multicastLock.isHeld()) {
                    multicastLock.acquire();
                }
            } else if (multicastLock != null && multicastLock.isHeld()) {
                multicastLock.release();
            }
        } catch (Throwable ignored) {
        }
    }

    NsgoView.HostHandler multicastLockHandler() {
        return (data, reply) -> {
            boolean hold = true;
            if (data instanceof Map<?, ?> m && m.get("hold") instanceof Boolean b) {
                hold = b;
            }
            setMulticastLockHeld(hold);
            reply.resolve(Map.of("ok", true, "held", hold));
        };
    }

    static void attachHostHandlers(NsgoView view, AirSendApp app, MediaHost mediaHost) {
        view.handle("publish.fill", new FillHost(MainActivity::currentActivity, app.getApplicationContext()));
        view.handle("media.pick", mediaHost.pickHandler());
        view.handle("media.save", mediaHost.saveHandler());
        view.handle("media.to_jpeg", mediaHost.toJpegHandler());
        view.handle("media.recent", mediaHost.recentHandler());
        view.handle("media.request_perm", mediaHost.requestPermHandler());
        view.handle("media.open_uri_stream", mediaHost.openUriStreamHandler());
        view.handle("media.export_uri", mediaHost.exportUriHandler());
        view.handle("files.save_download", mediaHost.saveDownloadHandler());
        view.handle("share.targets", new ShareTargetsHost(app.getApplicationContext()));
        view.handle("bg.permissions", new BackgroundPermHost(MainActivity::currentActivity, app.getApplicationContext()));
        view.handle("multicast.lock", app.multicastLockHandler());
    }
}
