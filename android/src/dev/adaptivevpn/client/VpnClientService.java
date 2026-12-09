package dev.adaptivevpn.client;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.ConnectivityManager;
import android.net.IpPrefix;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.NetworkRequest;
import android.net.VpnService;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.util.Log;
import java.io.File;
import java.io.IOException;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.net.UnknownHostException;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

public final class VpnClientService extends VpnService {
    static final String START = "dev.adaptivevpn.client.START";
    static final String STOP = "dev.adaptivevpn.client.STOP";
    // Leave room in Android's shared Binder buffer for LinkProperties and callbacks.
    static final int COMPAT_DIRECT_ROUTE_LIMIT = 1700;
    private static final String TAG = "AdaptiveVPN";
    private static final String CHANNEL = "vpn";
    private static volatile VpnClientService instance;
    private static volatile String status = "VPN отключён";
    private volatile boolean busy;
    private volatile boolean systemStart;
    private String connectedStatus;
    private DatagramSocket permissionSocket;
    private ParcelFileDescriptor stopSignal;
    private ParcelFileDescriptor tunnel;
    private Network tunnelNetwork;
    private ConnectivityManager.NetworkCallback networkCallback;
    private ConnectivityManager.NetworkCallback cellularRequest;
    private final Map<Network, UnderlyingNetwork> networks = new HashMap<>();
    private long networkRevision;
    private volatile Set<String> localExcludedApps = Collections.emptySet();
    private boolean limitDirectRoutes;
    private boolean stopping;
    private boolean destroyed;

    static {
        System.loadLibrary("avp");
    }

    static String status() {
        return status;
    }

    static boolean isBusy() {
        VpnClientService service = instance;
        return service != null && service.busy;
    }

    static boolean isSystemManaged() {
        VpnClientService service = instance;
        return service != null && (service.systemStart || service.isAlwaysOn());
    }

    static boolean isBlockingBypass() {
        VpnClientService service = instance;
        return service != null && service.isLockdownEnabled();
    }

    private native String runNative(String profile, String cache, int stopFd);

    @Override public void onCreate() {
        super.onCreate();
        instance = this;
    }

    @Override public synchronized int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent == null ? null : intent.getAction();
        boolean platformRequest = SERVICE_INTERFACE.equals(action);
        boolean alwaysOn = platformRequest || systemStart || isAlwaysOn();
        if (STOP.equals(action)) {
            if (alwaysOn) {
                return busy && !stopping ? START_STICKY : START_NOT_STICKY;
            }
            forgetManualResume();
            requestStop();
            return START_NOT_STICKY;
        }
        if (platformRequest) {
            systemStart = true;
            if (ProfileStore.wantsManualResume(this)) {
                forgetManualResume();
            }
        }
        if (busy) {
            return stopping ? START_NOT_STICKY : platformRequest ? START_REDELIVER_INTENT : START_STICKY;
        }
        boolean manual = START.equals(action);
        boolean restore = intent == null && ProfileStore.wantsManualResume(this);
        if (!alwaysOn && !manual && !restore) {
            stopSelf(startId);
            return START_NOT_STICKY;
        }
        connectedStatus = null;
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
        if (!isVpnPrepared()) {
            finishConnection("Android не предоставил разрешение на VPN");
            return START_NOT_STICKY;
        }
        if (manual && !alwaysOn && !ProfileStore.rememberManualResume(this, true)) {
            finishConnection("Не удалось сохранить состояние VPN");
            return START_NOT_STICKY;
        }
        try {
            localExcludedApps = VpnPreferences.excludedApps(this);
            limitDirectRoutes = VpnPreferences.limitDirectRoutes(this);
            watchUnderlyingNetwork();
            ParcelFileDescriptor[] signal = ParcelFileDescriptor.createPipe();
            stopSignal = signal[1];
            File cache = new File(profile.getParentFile(), "policy.json");
            Thread worker = new Thread(() -> {
                String error;
                try {
                    error = runNative(profile.getAbsolutePath(), cache.getAbsolutePath(), signal[0].detachFd());
                } catch (RuntimeException | LinkageError failure) {
                    error = "Не удалось запустить VPN";
                }
                String result = error;
                getMainExecutor().execute(() -> finishConnection(result));
            }, "avp-tunnel");
            try {
                worker.start();
            } catch (RuntimeException failed) {
                signal[0].close();
                throw failed;
            }
            Log.i(TAG, alwaysOn ? "START_ALWAYS_ON" : manual ? "START_MANUAL" : "START_RESTORED");
        } catch (IOException | RuntimeException error) {
            finishConnection("Не удалось запустить VPN");
            return START_NOT_STICKY;
        }
        return platformRequest ? START_REDELIVER_INTENT : START_STICKY;
    }

    // Unlike prepare(), this checks ownership without asking Android to change the VPN owner.
    private boolean isVpnPrepared() {
        try {
            if (permissionSocket == null) {
                permissionSocket = new DatagramSocket(null);
            }
            return protect(permissionSocket);
        } catch (IOException error) {
            return false;
        }
    }

    private void closePermissionSocket() {
        if (permissionSocket != null) {
            permissionSocket.close();
            permissionSocket = null;
        }
    }

    private void forgetManualResume() {
        if (!ProfileStore.rememberManualResume(this, false)) {
            Log.w(TAG, "Could not clear manual VPN start preference");
        }
    }

    private synchronized void requestStop() {
        if (busy) {
            stopping = true;
            status = "Отключение…";
            closeStopSignal();
            notifyAll();
        } else {
            stopSelf();
        }
    }

    private synchronized void finishConnection(String error) {
        stopWatchingNetwork();
        closeStopSignal();
        closeTunnel();
        closePermissionSocket();
        if (destroyed) {
            return;
        }
        forgetManualResume();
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
        tunnelNetwork = null;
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

    @Override public synchronized void onRevoke() {
        if (!destroyed) {
            forgetManualResume();
            requestStop();
        }
    }

    @Override public synchronized void onDestroy() {
        destroyed = true;
        stopping = true;
        stopWatchingNetwork();
        closeStopSignal();
        closeTunnel();
        closePermissionSocket();
        notifyAll();
        if (instance == this) {
            instance = null;
            if (busy) {
                status = "VPN отключён";
            }
        }
        busy = false;
        super.onDestroy();
    }

    private static final class UnderlyingNetwork {
        NetworkCapabilities capabilities;
        boolean blocked = true;

        boolean cellular() {
            return capabilities != null && capabilities.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR);
        }

        int priority() {
            if (blocked || capabilities == null
                    || !capabilities.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_SUSPENDED)
                    || capabilities.hasCapability(NetworkCapabilities.NET_CAPABILITY_CAPTIVE_PORTAL)) {
                return -1;
            }
            // Keep the current network if Android cannot validate either path.
            if (!capabilities.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)) {
                return 0;
            }
            if (capabilities.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)) {
                return 3;
            }
            if (capabilities.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)) {
                return 2;
            }
            return 1;
        }
    }

    private void watchUnderlyingNetwork() {
        ConnectivityManager manager = getSystemService(ConnectivityManager.class);
        ConnectivityManager.NetworkCallback callback = new ConnectivityManager.NetworkCallback() {
            @Override public void onAvailable(Network network) {
                synchronized (VpnClientService.this) {
                    if (networkCallback == this) {
                        networks.put(network, new UnderlyingNetwork());
                    }
                }
            }

            @Override public void onCapabilitiesChanged(Network network, NetworkCapabilities capabilities) {
                synchronized (VpnClientService.this) {
                    UnderlyingNetwork candidate = networks.get(network);
                    if (networkCallback == this && candidate != null) {
                        int before = candidate.priority();
                        boolean wasCellular = candidate.cellular();
                        candidate.capabilities = capabilities;
                        if (before != candidate.priority() || wasCellular != candidate.cellular()) {
                            networksChanged();
                        }
                    }
                }
            }

            @Override public void onBlockedStatusChanged(Network network, boolean blocked) {
                synchronized (VpnClientService.this) {
                    UnderlyingNetwork candidate = networks.get(network);
                    if (networkCallback == this && candidate != null) {
                        int before = candidate.priority();
                        candidate.blocked = blocked;
                        if (before != candidate.priority()) {
                            networksChanged();
                        }
                    }
                }
            }

            @Override public void onLost(Network network) {
                synchronized (VpnClientService.this) {
                    if (networkCallback == this && networks.remove(network) != null) {
                        networksChanged();
                    }
                }
            }
        };
        NetworkRequest request = new NetworkRequest.Builder()
                .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                .build();
        manager.registerNetworkCallback(request, callback, new Handler(Looper.getMainLooper()));
        networkCallback = callback;
    }

    private void networksChanged() {
        networkRevision++;
        notifyAll();
        if (tunnelNetwork != null) {
            UnderlyingNetwork current = networks.get(tunnelNetwork);
            if ((current == null || current.priority() < 0) && setUnderlyingNetworks(new Network[0])) {
                tunnelNetwork = null;
            }
        }
    }

    private synchronized void stopWatchingNetwork() {
        requestCellular(false);
        if (networkCallback != null) {
            getSystemService(ConnectivityManager.class).unregisterNetworkCallback(networkCallback);
            networkCallback = null;
            networks.clear();
            notifyAll();
        }
    }

    // Called by Go before the socket is used. Duplicating the descriptor leaves
    // ownership with Go while Android binds the same socket to the chosen network.
    private synchronized int protectSocket(int fd, long network) {
        if (!canUseNetwork(Network.fromNetworkHandle(network))) {
            return -1;
        }
        if (!protect(fd)) {
            return 0;
        }
        try (ParcelFileDescriptor socket = ParcelFileDescriptor.fromFd(fd)) {
            Network.fromNetworkHandle(network).bindSocket(socket.getFileDescriptor());
            return 1;
        } catch (IOException failure) {
            return -1;
        }
    }

    private boolean canUseNetwork(Network network) {
        UnderlyingNetwork candidate = networks.get(network);
        return !stopping && candidate != null && candidate.priority() >= 0;
    }

    // The first value is the revision, followed by handle, priority and cellular triples.
    private synchronized long[] awaitNetworks(long previousRevision) {
        if (networkCallback != null && !stopping && networkRevision == previousRevision) {
            try {
                wait(1000);
            } catch (InterruptedException interrupted) {
                Thread.currentThread().interrupt();
                return new long[0];
            }
        }
        if (stopping || networkCallback == null) {
            return new long[0];
        }
        // Android only binds a revoke callback once the TUN exists.
        if (tunnel == null && !isVpnPrepared()) {
            forgetManualResume();
            requestStop();
            return new long[0];
        }
        if (networkRevision == previousRevision) {
            return new long[]{networkRevision};
        }
        long[] snapshot = new long[1 + 3 * networks.size()];
        int next = 0;
        snapshot[next++] = networkRevision;
        for (Map.Entry<Network, UnderlyingNetwork> entry : networks.entrySet()) {
            UnderlyingNetwork candidate = entry.getValue();
            int priority = candidate.priority();
            if (priority >= 0) {
                snapshot[next++] = entry.getKey().getNetworkHandle();
                snapshot[next++] = priority;
                snapshot[next++] = candidate.cellular() ? 1 : 0;
            }
        }
        return java.util.Arrays.copyOf(snapshot, next);
    }

    private synchronized boolean updateTunnelNetwork(long handle) {
        Network network = Network.fromNetworkHandle(handle);
        if (tunnel == null || !canUseNetwork(network) || !setUnderlyingNetworks(new Network[]{network})) {
            return false;
        }
        if (!network.equals(tunnelNetwork)) {
            Log.i(TAG, "MIGRATED");
        }
        tunnelNetwork = network;
        if (connectedStatus != null) {
            status = connectedStatus;
        }
        return true;
    }

    private synchronized void requestCellular(boolean needed) {
        ConnectivityManager manager = getSystemService(ConnectivityManager.class);
        if (!needed && cellularRequest != null) {
            manager.unregisterNetworkCallback(cellularRequest);
            cellularRequest = null;
        } else if (needed && cellularRequest == null && networkCallback != null && !stopping) {
            ConnectivityManager.NetworkCallback request = new ConnectivityManager.NetworkCallback() {};
            try {
                manager.requestNetwork(new NetworkRequest.Builder()
                        .addTransportType(NetworkCapabilities.TRANSPORT_CELLULAR)
                        .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                        .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                        .build(), request);
                cellularRequest = request;
            } catch (RuntimeException unavailable) {
                Log.d(TAG, "Cellular network request unavailable");
            }
        }
    }

    private synchronized int establishTunnel(String encoded, long network) {
        if (stopping) {
            return -1;
        }
        if (!canUseNetwork(Network.fromNetworkHandle(network))) {
            return -3;
        }
        try {
            JSONObject settings = new JSONObject(encoded);
            Network underlying = Network.fromNetworkHandle(network);
            Builder builder = new Builder()
                    .setSession("AdaptiveVPN")
                    .setUnderlyingNetworks(new Network[]{underlying})
                    .setMtu(settings.getInt("mtu"))
                    .addAddress(settings.getString("address"), 32)
                    .addRoute("0.0.0.0", 0);
            // The client must be able to reach the server outside its own tunnel.
            builder.addDisallowedApplication(getPackageName());
            applyDirectRoutes(builder, settings.getJSONArray("direct"));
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
            tunnelNetwork = underlying;
            closePermissionSocket();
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

    private void applyDirectRoutes(Builder builder, JSONArray direct) throws JSONException, UnknownHostException {
        List<IpPrefix> prefixes = new ArrayList<>(direct.length());
        for (int i = 0; i < direct.length(); i++) {
            String[] prefix = direct.getString(i).split("/", 2);
            prefixes.add(new IpPrefix(InetAddress.getByName(prefix[0]), Integer.parseInt(prefix[1])));
        }
        if (limitDirectRoutes && prefixes.size() > COMPAT_DIRECT_ROUTE_LIMIT) {
            // Policy prefixes are disjoint, so widest first keeps the most addresses direct.
            prefixes.sort(Comparator.comparingInt(IpPrefix::getPrefixLength));
            Log.i(TAG, "DIRECT_ROUTES_LIMITED installed=" + COMPAT_DIRECT_ROUTE_LIMIT
                    + " available=" + prefixes.size());
            prefixes = prefixes.subList(0, COMPAT_DIRECT_ROUTE_LIMIT);
        }
        for (IpPrefix prefix : prefixes) {
            builder.excludeRoute(prefix);
        }
    }

    private synchronized void reconnecting() {
        if (!stopping) {
            boolean available = networks.values().stream().anyMatch(network -> network.priority() >= 0);
            status = available ? "Переподключение VPN…" : "Ожидание сети…";
            Log.i(TAG, available ? "RECONNECTING" : "WAITING_FOR_NETWORK");
        }
    }

    private synchronized void connected(long revision, boolean cached) {
        if (!stopping) {
            String version = Long.toUnsignedString(revision);
            connectedStatus = "VPN подключён · политика " + version + (cached ? " из кэша" : "");
            status = connectedStatus;
            Log.i(TAG, "CONNECTED policy=" + version + " source=" + (cached ? "cache" : "server"));
        }
    }

    private synchronized void policyUpdated(long revision, boolean failed) {
        if (!stopping) {
            String version = Long.toUnsignedString(revision);
            connectedStatus = "VPN подключён · политика " + version + (failed ? " · ошибка обновления" : "");
            status = connectedStatus;
            Log.i(TAG, (failed ? "POLICY_RETAINED " : "POLICY_APPLIED ") + version);
        }
    }
}
