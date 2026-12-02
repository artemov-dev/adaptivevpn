package dev.adaptivevpn.client;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.IpPrefix;
import android.net.VpnService;
import android.os.ParcelFileDescriptor;
import android.util.Log;
import java.io.File;
import java.io.IOException;
import java.net.InetAddress;
import org.json.JSONArray;
import org.json.JSONObject;

public final class VpnClientService extends VpnService {
    static final String STOP = "dev.adaptivevpn.client.STOP";
    private static final String TAG = "AdaptiveVPN";
    private static final String CHANNEL = "vpn";
    private static volatile boolean busy;
    private static volatile String status = "VPN отключён";
    private ParcelFileDescriptor stopSignal;
    private boolean stopping;

    static {
        System.loadLibrary("avp");
    }

    static String status() {
        return status;
    }

    static boolean isBusy() {
        return busy;
    }

    private native String runNative(String profile, String cache, int stopFd);

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && STOP.equals(intent.getAction())) {
            requestStop();
            return START_NOT_STICKY;
        }
        if (busy) {
            return START_NOT_STICKY;
        }
        busy = true;
        status = "Получение политики и подключение…";
        NotificationManager notifications = getSystemService(NotificationManager.class);
        notifications.createNotificationChannel(new NotificationChannel(
                CHANNEL, "VPN-подключение", NotificationManager.IMPORTANCE_LOW));
        startForeground(1, new Notification.Builder(this, CHANNEL)
                .setSmallIcon(android.R.drawable.stat_sys_upload)
                .setContentTitle("AdaptiveVPN")
                .setContentText(status)
                .setOngoing(true)
                .build());
        File profile = ProfileStore.active(this);
        if (profile == null) {
            finishConnection("Импортируйте профиль");
            return START_NOT_STICKY;
        }
        try {
            ParcelFileDescriptor[] signal = ParcelFileDescriptor.createPipe();
            stopSignal = signal[1];
            int readFd = signal[0].detachFd();
            File cache = new File(profile.getParentFile(), "policy.json");
            new Thread(() -> {
                String error = runNative(profile.getAbsolutePath(), cache.getAbsolutePath(), readFd);
                getMainExecutor().execute(() -> finishConnection(error));
            }, "avp-tunnel").start();
        } catch (IOException error) {
            finishConnection("Не удалось запустить VPN");
        }
        return START_NOT_STICKY;
    }

    private synchronized void requestStop() {
        if (busy) {
            stopping = true;
            status = "Отключение…";
            closeStopSignal();
        } else {
            stopSelf();
        }
    }

    private synchronized void finishConnection(String error) {
        closeStopSignal();
        if (error == null || stopping) {
            status = "VPN отключён";
            Log.i(TAG, "STOPPED");
        } else {
            status = "Ошибка VPN: " + error;
            Log.e(TAG, "VPN session failed: " + error);
        }
        stopping = false;
        busy = false;
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
    }

    private void closeStopSignal() {
        if (stopSignal != null) {
            try {
                stopSignal.close();
            } catch (IOException error) {
                Log.w(TAG, "Could not close the VPN stop signal");
            }
            stopSignal = null;
        }
    }

    @Override public void onRevoke() {
        requestStop();
    }

    @Override public void onDestroy() {
        if (busy) {
            requestStop();
        }
        super.onDestroy();
    }

    // Called by the Go transport before its UDP socket sends any packets.
    private boolean protectSocket(int fd) {
        return protect(fd);
    }

    private synchronized int establishTunnel(String encoded) {
        if (stopping) {
            return -1;
        }
        try {
            JSONObject settings = new JSONObject(encoded);
            Builder builder = new Builder()
                    .setSession("AdaptiveVPN")
                    .setMtu(settings.getInt("mtu"))
                    .addAddress(settings.getString("address"), 32)
                    .addRoute("0.0.0.0", 0);
            JSONArray direct = settings.getJSONArray("direct");
            for (int i = 0; i < direct.length(); i++) {
                String[] prefix = direct.getString(i).split("/", 2);
                builder.excludeRoute(new IpPrefix(InetAddress.getByName(prefix[0]), Integer.parseInt(prefix[1])));
            }
            JSONArray dns = settings.optJSONArray("dns");
            if (dns != null) {
                for (int i = 0; i < dns.length(); i++) {
                    String resolver = dns.getString(i);
                    builder.addDnsServer(resolver).addRoute(resolver, 32);
                }
            }
            JSONArray excluded = settings.getJSONArray("excluded");
            for (int i = 0; i < excluded.length(); i++) {
                try {
                    builder.addDisallowedApplication(excluded.getString(i));
                } catch (PackageManager.NameNotFoundException absent) {
                    // This device need not have all apps from the owner's list.
                }
            }
            try (ParcelFileDescriptor descriptor = builder.establish()) {
                return descriptor == null ? -1 : descriptor.detachFd();
            }
        } catch (Exception error) {
            Log.e(TAG, "Could not apply the VPN network settings", error);
            return -1;
        }
    }

    private synchronized void connected(long revision, boolean cached) {
        if (!stopping) {
            String version = Long.toUnsignedString(revision);
            status = "VPN подключён · политика " + version + (cached ? " из кэша" : "");
            Log.i(TAG, "CONNECTED policy=" + version + " source=" + (cached ? "cache" : "server"));
        }
    }
}
