package dev.breadway.breadpair;

import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothDevice;
import android.bluetooth.BluetoothGatt;
import android.bluetooth.BluetoothGattCallback;
import android.bluetooth.BluetoothGattCharacteristic;
import android.bluetooth.BluetoothGattDescriptor;
import android.bluetooth.BluetoothGattService;
import android.bluetooth.BluetoothProfile;
import android.bluetooth.BluetoothStatusCodes;
import android.content.Context;
import android.os.Handler;
import android.util.Log;

import org.json.JSONObject;

import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.util.ArrayDeque;
import java.util.UUID;

/**
 * The Bluetooth connection to the paired laptop. It waits with autoConnect
 * because Android suspends an app's scans while the screen is off, but leaves
 * a pending connection to a known address in place. Everything runs on the
 * handler's thread.
 */
final class LaptopLink {
    private static final UUID SERVICE = UUID.fromString("8a6e1b20-7c4d-4e2a-9f31-b6d0a4c85e17");
    private static final UUID UP = UUID.fromString("8a6e1b21-7c4d-4e2a-9f31-b6d0a4c85e17");
    private static final UUID DOWN = UUID.fromString("8a6e1b22-7c4d-4e2a-9f31-b6d0a4c85e17");
    private static final UUID CCCD = UUID.fromString("00002902-0000-1000-8000-00805f9b34fb");
    private static final long RETRY_MS = 2000;
    private static final long SETUP_MS = 20000;

    interface Listener {
        void onLink(boolean up);
        void onMessage(JSONObject message);
    }

    private final Context context;
    private final Handler handler;
    private final Listener listener;
    private final ArrayDeque<byte[]> chunks = new ArrayDeque<>();
    private final Runnable retry = this::connect;
    private final Runnable setupTimeout = () -> drop("setup timed out");

    private BluetoothAdapter adapter;
    private String address;
    private byte[] key;
    private BluetoothGatt gatt;
    private BluetoothGattCharacteristic upChar;
    private Link link;
    private int mtu;
    private boolean writing;
    private boolean up;

    LaptopLink(Context context, Handler handler, Listener listener) {
        this.context = context;
        this.handler = handler;
        this.listener = listener;
    }

    void start(BluetoothAdapter adapter, String address, byte[] key) {
        stop();
        this.adapter = adapter;
        this.address = address;
        this.key = key;
        connect();
    }

    void stop() {
        adapter = null;
        close();
    }

    boolean isUp() {
        return up;
    }

    void send(JSONObject message) {
        if (!up) return;
        try {
            queue(link.seal(message.toString().getBytes(StandardCharsets.UTF_8)));
        } catch (GeneralSecurityException e) {
            Log.w(CompanionService.TAG, "message not sent: " + e.getMessage());
        }
    }

    private void connect() {
        if (adapter == null || gatt != null) return;
        if (!adapter.isEnabled()) return;
        gatt = adapter.getRemoteLeDevice(address, BluetoothDevice.ADDRESS_TYPE_PUBLIC)
                .connectGatt(context, true, callback, BluetoothDevice.TRANSPORT_LE,
                        BluetoothDevice.PHY_LE_1M_MASK, handler);
        if (gatt == null) handler.postDelayed(retry, RETRY_MS);
    }

    private void close() {
        handler.removeCallbacks(retry);
        handler.removeCallbacks(setupTimeout);
        if (gatt != null) {
            gatt.disconnect();
            gatt.close();
        }
        gatt = null;
        upChar = null;
        link = null;
        writing = false;
        chunks.clear();
        if (up) {
            up = false;
            listener.onLink(false);
        }
    }

    private void drop(String why) {
        Log.i(CompanionService.TAG, "link dropped: " + why);
        close();
        if (adapter != null) handler.postDelayed(retry, RETRY_MS);
    }

    private void queue(byte[] message) {
        // Three bytes of the MTU are the write header.
        chunks.addAll(Link.split(message, Math.min(mtu - 3, 512)));
        pump();
    }

    private void pump() {
        if (writing || chunks.isEmpty() || gatt == null) return;
        int rc = gatt.writeCharacteristic(upChar, chunks.poll(), BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT);
        if (rc != BluetoothStatusCodes.SUCCESS) drop("write refused " + rc);
        else writing = true;
    }

    private final BluetoothGattCallback callback = new BluetoothGattCallback() {
        @Override public void onConnectionStateChange(BluetoothGatt g, int status, int state) {
            if (g != gatt) return;
            if (state == BluetoothProfile.STATE_CONNECTED) {
                handler.postDelayed(setupTimeout, SETUP_MS);
                mtu = 23;
                if (!g.requestMtu(247)) drop("mtu refused");
            } else if (state == BluetoothProfile.STATE_DISCONNECTED) {
                drop("disconnected " + status);
            }
        }

        @Override public void onMtuChanged(BluetoothGatt g, int size, int status) {
            if (g != gatt) return;
            if (status == BluetoothGatt.GATT_SUCCESS) mtu = size;
            if (link == null && !g.discoverServices()) drop("discovery refused");
        }

        @Override public void onServiceChanged(BluetoothGatt g) {
            if (g == gatt) drop("the laptop's service changed");
        }

        @Override public void onServicesDiscovered(BluetoothGatt g, int status) {
            if (g != gatt || link != null) return;
            BluetoothGattService s = g.getService(SERVICE);
            BluetoothGattCharacteristic down = s == null ? null : s.getCharacteristic(DOWN);
            upChar = s == null ? null : s.getCharacteristic(UP);
            BluetoothGattDescriptor cccd = down == null ? null : down.getDescriptor(CCCD);
            if (upChar == null || cccd == null) {
                drop("the laptop is not running phone daemon");
                return;
            }
            g.setCharacteristicNotification(down, true);
            int rc = g.writeDescriptor(cccd, BluetoothGattDescriptor.ENABLE_INDICATION_VALUE);
            if (rc != BluetoothStatusCodes.SUCCESS) drop("subscribe refused " + rc);
        }

        @Override public void onDescriptorWrite(BluetoothGatt g, BluetoothGattDescriptor d, int status) {
            if (g != gatt) return;
            if (status != BluetoothGatt.GATT_SUCCESS) {
                drop("subscribe failed " + status);
                return;
            }
            link = new Link(key);
            queue(link.hello());
        }

        @Override public void onCharacteristicWrite(BluetoothGatt g, BluetoothGattCharacteristic c, int status) {
            if (g != gatt) return;
            writing = false;
            if (status != BluetoothGatt.GATT_SUCCESS) drop("write failed " + status);
            else pump();
        }

        @Override public void onCharacteristicChanged(BluetoothGatt g, BluetoothGattCharacteristic c, byte[] value) {
            if (g != gatt || link == null) return;
            try {
                byte[] whole = link.join(value);
                if (whole == null) return;
                byte[] plain = link.open(whole);
                if (plain == null) return;
                // The laptop speaks first, so a message that opens is proof
                // that it holds the key. Nothing is sent before that.
                if (!up) {
                    handler.removeCallbacks(setupTimeout);
                    up = true;
                    listener.onLink(true);
                }
                listener.onMessage(new JSONObject(new String(plain, StandardCharsets.UTF_8)));
            } catch (Exception e) {
                drop("bad message: " + e.getClass().getSimpleName());
            }
        }
    };
}
