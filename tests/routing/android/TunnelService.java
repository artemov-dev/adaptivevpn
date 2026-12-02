package dev.adaptivevpn.routing;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.Intent;
import android.net.VpnService;
import android.os.ParcelFileDescriptor;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructPollfd;
import android.util.Log;
import java.io.IOException;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;

public final class TunnelService extends VpnService {
    static final String ACTION_STOP = "dev.adaptivevpn.routing.STOP";
    private static final int IP_HEADER = 20;
    private static final int UDP_HEADER = 8;
    private static final String EXCLUDED = "dev.adaptivevpn.routing.excluded";
    private volatile boolean running;

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_STOP.equals(intent.getAction())) {
            if (running) {
                running = false;
            } else {
                stopSelf();
            }
            return START_NOT_STICKY;
        }
        NotificationManager notifications = getSystemService(NotificationManager.class);
        notifications.createNotificationChannel(new NotificationChannel(
                "routing", "Routing test", NotificationManager.IMPORTANCE_LOW));
        startForeground(1, new Notification.Builder(this, "routing")
                .setSmallIcon(android.R.drawable.stat_sys_upload)
                .setContentTitle("AdaptiveVPN routing test")
                .build());
        if (!running) {
            running = true;
            new Thread(this::relay, "test-vpn").start();
        }
        return START_NOT_STICKY;
    }

    @Override
    public void onDestroy() {
        running = false;
        super.onDestroy();
    }

    @Override
    public void onRevoke() {
        running = false;
        super.onRevoke();
    }

    private void relay() {
        try (DatagramSocket socket = new DatagramSocket()) {
            if (!protect(socket)) {
                throw new IOException("Unable to protect UDP relay socket");
            }
            InetAddress destination = InetAddress.getByName(ProbeActivity.HOST);
            socket.connect(destination, ProbeActivity.PORT);
            socket.setSoTimeout(3000);
            try (ParcelFileDescriptor tunnel = new Builder()
                    .setSession("AdaptiveVPN routing test")
                    .addAddress("192.0.2.1", 32)
                    .addRoute(destination, 32)
                    .addDisallowedApplication(EXCLUDED)
                    .establish()) {
                if (tunnel == null) {
                    throw new IOException("VPN permission required");
                }
                StructPollfd descriptor = new StructPollfd();
                descriptor.fd = tunnel.getFileDescriptor();
                descriptor.events = (short) OsConstants.POLLIN;
                StructPollfd[] descriptors = {descriptor};
                byte[] packet = new byte[1500];
                Log.i(ProbeActivity.TAG, "TUN_READY");
                while (running) {
                    if (Os.poll(descriptors, 500) == 0) {
                        continue;
                    }
                    int count = Os.read(descriptor.fd, packet, 0, packet.length);
                    byte[] reply = forward(packet, count, destination.getAddress(), socket);
                    if (reply != null && Os.write(descriptor.fd, reply, 0, reply.length) != reply.length) {
                        throw new IOException("Incomplete TUN packet write");
                    }
                }
            }
        } catch (Exception error) {
            Log.e(ProbeActivity.TAG, "TUN_FAILED", error);
        } finally {
            Log.i(ProbeActivity.TAG, "TUN_STOPPED");
            stopSelf();
        }
    }

    private static byte[] forward(byte[] packet, int count, byte[] destination, DatagramSocket socket)
            throws IOException {
        if (count < IP_HEADER + UDP_HEADER || packet[0] != 0x45 || packet[9] != 17
                || !Arrays.equals(Arrays.copyOfRange(packet, 16, 20), destination)) {
            return null;
        }
        ByteBuffer request = ByteBuffer.wrap(packet, 0, count);
        int flags = Short.toUnsignedInt(request.getShort(6));
        int sourcePort = Short.toUnsignedInt(request.getShort(IP_HEADER));
        int destinationPort = Short.toUnsignedInt(request.getShort(IP_HEADER + 2));
        int udpSize = Short.toUnsignedInt(request.getShort(IP_HEADER + 4));
        if ((flags & 0x3fff) != 0 || destinationPort != ProbeActivity.PORT
                || udpSize <= UDP_HEADER || udpSize > count - IP_HEADER) {
            return null;
        }
        String token = new String(packet, IP_HEADER + UDP_HEADER, udpSize - UDP_HEADER, StandardCharsets.US_ASCII);
        if (!token.matches("[a-zA-Z0-9-]{1,48}")) {
            return null;
        }
        byte[] forwarded = ("relay:" + token).getBytes(StandardCharsets.US_ASCII);
        socket.send(new DatagramPacket(forwarded, forwarded.length));
        DatagramPacket echoed = new DatagramPacket(new byte[128], 128);
        socket.receive(echoed);
        if (!Arrays.equals(forwarded, Arrays.copyOf(echoed.getData(), echoed.getLength()))) {
            throw new IOException("The relay receiver did not echo the request");
        }

        ByteBuffer reply = ByteBuffer.allocate(IP_HEADER + UDP_HEADER + echoed.getLength());
        reply.put((byte) 0x45).put((byte) 0).putShort((short) reply.capacity());
        reply.putInt(0).put((byte) 64).put((byte) 17).putShort((short) 0);
        reply.put(destination).put(packet, 12, 4);
        reply.putShort((short) destinationPort).putShort((short) sourcePort);
        reply.putShort((short) (UDP_HEADER + echoed.getLength())).putShort((short) 0);
        reply.put(echoed.getData(), 0, echoed.getLength());

        int sum = 0;
        for (int offset = 0; offset < IP_HEADER; offset += 2) {
            sum += Short.toUnsignedInt(reply.getShort(offset));
        }
        while (sum > 0xffff) {
            sum = (sum & 0xffff) + (sum >>> 16);
        }
        reply.putShort(10, (short) ~sum);
        Log.i(ProbeActivity.TAG, "TUN_RELAY " + token);
        return reply.array();
    }
}
