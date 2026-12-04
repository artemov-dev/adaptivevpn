package dev.adaptivevpn.client;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.ConnectivityManager;
import android.net.IpPrefix;
import android.net.Network;
import android.net.VpnService;
import android.os.ParcelFileDescriptor;
import android.util.Log;
import java.io.File;
import java.io.IOException;
import java.net.InetAddress;
import java.util.Collections;
import java.util.HashSet;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;

public final class VpnClientService extends VpnService {
    static final String STOP = "dev.adaptivevpn.client.STOP";
    private static final String TAG = "AdaptiveVPN";
    private static final String CHANNEL = "vpn";
    private static volatile boolean busy;
    private static volatile String status = "VPN отключён";
    private ParcelFileDescriptor stopSignal;
    private ParcelFileDescriptor tunnel;
    private volatile Set<String> localExcludedApps = Collections.emptySet();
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
        localExcludedApps = AppExclusions.read(this);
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
        closeTunnel();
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

    private void closeTunnel() {
        if (tunnel != null) {
            try {
                tunnel.close();
            } catch (IOException error) {
                Log.w(TAG, "Could not close the VPN interface");
            }
            tunnel = null;
        }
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

    private long networkHandle() {
        ConnectivityManager manager = getSystemService(ConnectivityManager.class);
        Network network = manager.getActiveNetwork();
        return network == null ? 0 : network.getNetworkHandle();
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
            // The service needs the physical default network for DNS and recovery.
            builder.addDisallowedApplication(getPackageName());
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
            Set<String> excluded = new HashSet<>(localExcludedApps);
            JSONArray serverExcluded = settings.getJSONArray("excluded");
            for (int i = 0; i < serverExcluded.length(); i++) {
                excluded.add(serverExcluded.getString(i));
            }
            excluded.remove(getPackageName());
            for (String app : excluded) {
                try {
                    builder.addDisallowedApplication(app);
                } catch (PackageManager.NameNotFoundException absent) {
                    // This device need not have every app from the combined list.
                }
            }
            // Keep the IPv4-only VPN established while Go replaces its QUIC session.
            // Android blocks unconfigured IPv6 for the apps covered by this VPN.
            ParcelFileDescriptor descriptor = builder.establish();
            if (descriptor == null) {
                return -1;
            }
            closeTunnel();
            tunnel = descriptor;
            try {
                return descriptor.dup().detachFd();
            } catch (IOException error) {
                Log.e(TAG, "Could not duplicate the new VPN interface", error);
                return -2;
            }
        } catch (Exception error) {
            Log.e(TAG, "Could not apply the VPN network settings", error);
            return -1;
        }
    }

    private synchronized void reconnecting() {
        if (!stopping) {
            status = "Переподключение VPN…";
            Log.i(TAG, "RECONNECTING");
        }
    }

    private synchronized void connected(long revision, boolean cached) {
        if (!stopping) {
            String version = Long.toUnsignedString(revision);
            status = "VPN подключён · политика " + version + (cached ? " из кэша" : "");
            Log.i(TAG, "CONNECTED policy=" + version + " source=" + (cached ? "cache" : "server"));
        }
    }

    private synchronized void policyUpdated(long revision, boolean failed) {
        if (!stopping) {
            String version = Long.toUnsignedString(revision);
            status = "VPN подключён · политика " + version + (failed ? " · ошибка обновления" : "");
            Log.i(TAG, (failed ? "POLICY_RETAINED " : "POLICY_APPLIED ") + version);
        }
    }
}
