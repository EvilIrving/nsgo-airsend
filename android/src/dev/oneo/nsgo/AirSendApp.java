package dev.oneo.nsgo;

import android.app.Application;
import dev.oneo.nsgo.NsgoEngine;

/** Keeps the NSGo engine alive in the application so AirSend runs without an Activity. */
public final class AirSendApp extends Application {
    private NsgoEngine engine;

    @Override
    public void onCreate() {
        super.onCreate();
        engine = new NsgoEngine(this);
    }

    public synchronized NsgoEngine engine() {
        if (engine == null || (!engine.isAlive() && !engine.canStart())) {
            engine = new NsgoEngine(this);
        }
        return engine;
    }
}
