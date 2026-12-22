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

    public NsgoEngine engine() {
        return engine;
    }
}
