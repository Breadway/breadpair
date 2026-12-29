package dev.breadway.breadpair;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothManager;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.ServiceInfo;
import android.net.wifi.WifiManager;
import android.net.wifi.p2p.WifiP2pConfig;
import android.net.wifi.p2p.WifiP2pManager;
import android.os.BatteryManager;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import android.util.Log;

import org.json.JSONException;
import org.json.JSONObject;

/**
 * Foreground service that keeps the link to the paired laptop, and joins the
 * laptop's Wi-Fi Direct group when it asks. The wake and Wi-Fi locks are held
 * only while that group is wanted, so waiting costs no lock.
 */
public class CompanionService extends Service implements LaptopLink.Listener {
    static final String TAG = "breadpair";
    static final String ACTION_STOP = "dev.breadway.breadpair.STOP";
    static final String ACTION_PAIRED = "dev.breadway.breadpair.PAIRED";
    static final String ACTION_STATE = "dev.breadway.breadpair.STATE";
    private static final int NOTE_ID = 1;
    private static final String CHANNEL = "breadpair";
    private static final int JOIN_TRIES = 3;

    private static volatile CompanionService live;
    private static volatile String current;

    /** What the service is doing, or null when it is not running. */
    static String current() {
        return current;
    }

    private final Handler handler = new Handler(Looper.getMainLooper());
    private LaptopLink link;
    private PowerManager.WakeLock wakeLock;
    private WifiManager.WifiLock wifiLock;
    private WifiP2pManager p2p;
    private WifiP2pManager.Channel channel;
    private WifiP2pConfig wanted;
    private int lastLevel = -1;
    private boolean lastCharging;

    private final BroadcastReceiver receiver = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            if (Intent.ACTION_BATTERY_CHANGED.equals(intent.getAction())) battery(intent, false);
            else if (ACTION_PAIRED.equals(intent.getAction())) startLink();
            else if (BluetoothAdapter.ACTION_STATE_CHANGED.equals(intent.getAction())) {
                int s = intent.getIntExtra(BluetoothAdapter.EXTRA_STATE, 0);
                if (s == BluetoothAdapter.STATE_ON || s == BluetoothAdapter.STATE_TURNING_OFF) startLink();
            }
        }
    };

    /** Sends a message if the link is up. Safe from any thread. */
    static void post(JSONObject message) {
        CompanionService s = live;
        if (s != null) s.handler.post(() -> s.link.send(message));
    }

    @Override
    public void onCreate() {
        super.onCreate();
        NotificationChannel c = new NotificationChannel(CHANNEL, getString(R.string.channel_name), NotificationManager.IMPORTANCE_LOW);
        c.setDescription(getString(R.string.channel_desc));
        getSystemService(NotificationManager.class).createNotificationChannel(c);
        startForeground(NOTE_ID, notification("Starting"), ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE);

        wakeLock = getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "breadpair:group");
        wakeLock.setReferenceCounted(false);
        wifiLock = radioLock();
        wifiLock.setReferenceCounted(false);

        link = new LaptopLink(this, handler, this);
        IntentFilter f = new IntentFilter(Intent.ACTION_BATTERY_CHANGED);
        f.addAction(BluetoothAdapter.ACTION_STATE_CHANGED);
        f.addAction(ACTION_PAIRED);
        registerReceiver(receiver, f, RECEIVER_NOT_EXPORTED);
        live = this;
        startLink();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_STOP.equals(intent.getAction())) {
            stopSelf();
            return START_NOT_STICKY;
        }
        return START_STICKY;
    }

    @Override
    public void onDestroy() {
        live = null;
        unregisterReceiver(receiver);
        link.stop();
        leave();
        handler.removeCallbacksAndMessages(null);
        current = null;
        sendBroadcast(new Intent(ACTION_STATE).setPackage(getPackageName()));
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return null; }

    // Low latency mode is ignored while the screen is off, which is the case
    // that matters here, so this keeps the deprecated high performance mode.
    @SuppressWarnings("deprecation")
    private WifiManager.WifiLock radioLock() {
        return getSystemService(WifiManager.class).createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "breadpair:group");
    }

    private void startLink() {
        byte[] key = PairProvider.key(this);
        String laptop = PairProvider.laptop(this);
        BluetoothAdapter adapter = getSystemService(BluetoothManager.class).getAdapter();
        if (key == null || laptop == null) {
            state("Not paired. Plug in and run phone pair on the laptop");
        } else if (adapter == null || !adapter.isEnabled()) {
            link.stop();
            state("Bluetooth is off");
        } else {
            link.start(adapter, laptop, key);
            state("Waiting for the laptop");
        }
    }

    @Override
    public void onLink(boolean up) {
        state(up ? "Connected to the laptop" : "Waiting for the laptop");
        if (!up) return;
        battery(registerReceiver(null, new IntentFilter(Intent.ACTION_BATTERY_CHANGED)), true);
        Notifications.replay();
    }

    @Override
    public void onMessage(JSONObject m) {
        switch (m.optString("t")) {
            case "join" -> join(m.optString("ssid"), m.optString("passphrase"));
            case "leave" -> leave();
            case "dismiss" -> Notifications.dismiss(m.optString("key"));
            case "open" -> Notifications.open(m.optString("key"));
            case "action" -> Notifications.action(m.optString("key"), m.optInt("index", -1), m.optString("reply"));
            default -> { }
        }
    }

    private void battery(Intent i, boolean force) {
        if (i == null) return;
        int level = i.getIntExtra(BatteryManager.EXTRA_LEVEL, 0) * 100 / Math.max(1, i.getIntExtra(BatteryManager.EXTRA_SCALE, 100));
        boolean charging = i.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) != 0;
        if (!force && level == lastLevel && charging == lastCharging) return;
        lastLevel = level;
        lastCharging = charging;
        try {
            link.send(new JSONObject().put("t", "battery").put("level", level).put("charging", charging));
        } catch (JSONException e) {
            throw new AssertionError(e);
        }
    }

    private void join(String ssid, String passphrase) {
        WifiP2pConfig config;
        try {
            config = new WifiP2pConfig.Builder().setNetworkName(ssid).setPassphrase(passphrase).build();
        } catch (IllegalArgumentException e) {
            joined("bad-credentials");
            return;
        }
        p2p = getSystemService(WifiP2pManager.class);
        if (p2p == null) {
            joined("unsupported");
            return;
        }
        if (channel == null) channel = p2p.initialize(this, getMainLooper(), () -> channel = null);
        wanted = config;
        // Released by leave(). The timeout is for a laptop that vanished.
        wakeLock.acquire(4 * 60 * 60 * 1000L);
        wifiLock.acquire();
        state("Joining " + ssid);
        connect(config, 1);
    }

    private void connect(WifiP2pConfig config, int attempt) {
        if (wanted != config || channel == null) return;
        p2p.connect(channel, config, new WifiP2pManager.ActionListener() {
            @Override public void onSuccess() { watch(config, 0); }
            @Override public void onFailure(int reason) {
                if (attempt < JOIN_TRIES) handler.postDelayed(() -> connect(config, attempt + 1), 1500);
                else failed(config, "connect-" + reason);
            }
        });
    }

    private void watch(WifiP2pConfig config, int seconds) {
        if (wanted != config || channel == null) return;
        p2p.requestGroupInfo(channel, group -> {
            if (wanted != config) return;
            if (group != null && config.getNetworkName().equals(group.getNetworkName())) {
                state("On the direct link to the laptop");
                joined("ok");
            } else if (seconds < 30) {
                handler.postDelayed(() -> watch(config, seconds + 1), 1000);
            } else {
                failed(config, "timeout");
            }
        });
    }

    private void failed(WifiP2pConfig config, String why) {
        if (wanted != config) return;
        leave();
        joined(why);
    }

    private void joined(String result) {
        try {
            link.send(new JSONObject().put("t", "joined").put("result", result));
        } catch (JSONException e) {
            throw new AssertionError(e);
        }
    }

    private void leave() {
        if (wanted != null && p2p != null && channel != null) {
            p2p.cancelConnect(channel, null);
            p2p.removeGroup(channel, null);
            state(link.isUp() ? "Connected to the laptop" : "Waiting for the laptop");
        }
        wanted = null;
        if (wifiLock.isHeld()) wifiLock.release();
        if (wakeLock.isHeld()) wakeLock.release();
    }

    private void state(String s) {
        Log.i(TAG, s);
        current = s;
        getSystemService(NotificationManager.class).notify(NOTE_ID, notification(s));
        sendBroadcast(new Intent(ACTION_STATE).putExtra("state", s).setPackage(getPackageName()));
    }

    private Notification notification(String text) {
        PendingIntent stop = PendingIntent.getService(this, 0,
                new Intent(this, CompanionService.class).setAction(ACTION_STOP), PendingIntent.FLAG_IMMUTABLE);
        return new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat)
                .setColor(getColor(R.color.accent))
                .setContentTitle(getString(R.string.notification_title))
                .setContentText(text)
                .setOngoing(true)
                .addAction(new Notification.Action.Builder(null, "Stop", stop).build())
                .build();
    }
}
