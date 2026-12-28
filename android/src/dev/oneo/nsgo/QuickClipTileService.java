package dev.oneo.nsgo;

import android.app.PendingIntent;
import android.content.Intent;
import android.os.Build;
import android.service.quicksettings.Tile;
import android.service.quicksettings.TileService;

/**
 * Quick Settings Tile that pushes the current Android clipboard to the active AirSend target
 * via QuickClipActivity without pulling the user out of their foreground app.
 */
public final class QuickClipTileService extends TileService {
    @Override
    public void onStartListening() {
        super.onStartListening();
        Tile tile = getQsTile();
        if (tile != null) {
            tile.setState(Tile.STATE_INACTIVE);
            tile.updateTile();
        }
    }

    @Override
    public void onClick() {
        super.onClick();
        if (isLocked()) {
            unlockAndRun(this::launchQuickClip);
        } else {
            launchQuickClip();
        }
    }

    private void launchQuickClip() {
        Intent intent = QuickClipActivity.newQuickClipIntent(this);
        if (Build.VERSION.SDK_INT >= 34) {
            PendingIntent pi = PendingIntent.getActivity(
                    this, 0x4154, intent, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
            startActivityAndCollapse(pi);
        } else {
            startLegacy(intent);
        }
    }

    @SuppressWarnings("deprecation")
    private void startLegacy(Intent intent) {
        startActivityAndCollapse(intent);
    }
}
