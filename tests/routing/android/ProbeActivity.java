package dev.adaptivevpn.routing;

import android.app.Activity;
import android.os.Bundle;
import android.util.Log;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;

public final class ProbeActivity extends Activity {
    static final String TAG = "AdaptiveVPNRouting";
    static final String HOST = "10.0.2.2";
    static final int PORT = 38838;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        String token = getIntent().getStringExtra("token");
        if (token == null || !token.matches("[a-zA-Z0-9-]{1,48}")) {
            Log.e(TAG, "Invalid probe token");
            finish();
            return;
        }
        String target = getIntent().getStringExtra("target");
        if (target != null && !target.equals("2.56.24.1") && !target.equals("203.0.113.53")) {
            Log.e(TAG, "Invalid probe target");
            finish();
            return;
        }
        boolean dns = getIntent().getBooleanExtra("dns", false);
        new Thread(() -> probe(token, target == null ? HOST : target, dns), "network-probe").start();
    }

    private void probe(String token, String target, boolean dns) {
        try {
            String result = dns ? InetAddress.getByName(token + ".avp.test").getHostAddress() : echo(token, target);
            Log.i(TAG, "PROBE " + getPackageName() + " " + token + " " + result);
        } catch (Exception error) {
            Log.e(TAG, "PROBE_FAILED " + getPackageName() + " " + token, error);
        } finally {
            runOnUiThread(this::finish);
        }
    }

    private static String echo(String token, String target) throws Exception {
        byte[] request = token.getBytes(StandardCharsets.US_ASCII);
        try (DatagramSocket socket = new DatagramSocket()) {
            socket.setSoTimeout(5000);
            socket.connect(InetAddress.getByName(target), PORT);
            socket.send(new DatagramPacket(request, request.length));
            DatagramPacket reply = new DatagramPacket(new byte[128], 128);
            socket.receive(reply);
            return new String(reply.getData(), 0, reply.getLength(), StandardCharsets.US_ASCII);
        }
    }
}
