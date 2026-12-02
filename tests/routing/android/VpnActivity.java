package dev.adaptivevpn.routing;

import android.app.Activity;
import android.content.Intent;
import android.net.VpnService;
import android.os.Bundle;
import android.util.Log;

public final class VpnActivity extends Activity {
    private static final int CONSENT = 1;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        Intent service = new Intent(this, TunnelService.class);
        if (getIntent().getBooleanExtra("stop", false)) {
            startService(service.setAction(TunnelService.ACTION_STOP));
            finish();
            return;
        }
        Intent request = VpnService.prepare(this);
        if (request == null) {
            startTunnel();
        } else {
            startActivityForResult(request, CONSENT);
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent result) {
        super.onActivityResult(requestCode, resultCode, result);
        if (requestCode == CONSENT && resultCode == RESULT_OK) {
            startTunnel();
        } else {
            Log.e(ProbeActivity.TAG, "VPN permission denied");
            finish();
        }
    }

    private void startTunnel() {
        startForegroundService(new Intent(this, TunnelService.class));
        finish();
    }
}
