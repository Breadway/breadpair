package dev.breadway.breadpair;

import android.Manifest;
import android.app.Activity;
import android.app.NotificationManager;
import android.content.BroadcastReceiver;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.net.Uri;
import android.os.Bundle;
import android.os.PowerManager;
import android.provider.Settings;
import android.view.View;
import android.widget.Button;
import android.widget.ImageView;
import android.widget.TextView;

/**
 * One screen: the current state, what is still missing, and Start or Stop.
 * Everything that has to survive the screen turning off lives in
 * CompanionService.
 */
public class MainActivity extends Activity {
    private static final int PERMISSIONS = 1;
    private static final String[] NEEDED = {
            Manifest.permission.BLUETOOTH_CONNECT,
            Manifest.permission.NEARBY_WIFI_DEVICES,
            Manifest.permission.POST_NOTIFICATIONS,
            Manifest.permission.ACCESS_FINE_LOCATION
    };

    private final BroadcastReceiver stateReceiver = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            render();
        }
    };

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        setContentView(R.layout.activity_main);
        findViewById(R.id.permissions_button).setOnClickListener(v -> requestPermissions(NEEDED, PERMISSIONS));
        findViewById(R.id.notifications_button).setOnClickListener(v ->
                startActivity(new Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS)));
        findViewById(R.id.battery_button).setOnClickListener(v -> startActivity(new Intent(
                Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:" + getPackageName()))));
        findViewById(R.id.toggle).setOnClickListener(v -> toggle());
        // Opening the app is enough. The service is what matters, and the
        // button is easy to miss when the screen is driven remotely.
        if (hasPermissions()) startForegroundService(new Intent(this, CompanionService.class));
    }

    @Override
    protected void onResume() {
        super.onResume();
        registerReceiver(stateReceiver, new IntentFilter(CompanionService.ACTION_STATE), RECEIVER_NOT_EXPORTED);
        render();
    }

    @Override
    protected void onPause() {
        super.onPause();
        unregisterReceiver(stateReceiver);
    }

    private void toggle() {
        Intent service = new Intent(this, CompanionService.class);
        if (CompanionService.current() != null) stopService(service);
        else if (!hasPermissions()) requestPermissions(NEEDED, PERMISSIONS);
        else startForegroundService(service);
    }

    private void render() {
        String state = CompanionService.current();
        boolean linked = state != null && (state.startsWith("Connected") || state.startsWith("On the direct"));
        boolean trouble = state != null && (state.startsWith("Not paired") || state.startsWith("Bluetooth"));
        ((TextView) findViewById(R.id.status)).setText(state == null ? "Stopped" : state);
        tint(R.id.status_dot, linked ? R.color.good : trouble ? R.color.bad : state == null ? R.color.muted : R.color.accent);

        Button toggle = findViewById(R.id.toggle);
        toggle.setText(state == null ? "Start" : "Stop");
        toggle.setBackgroundResource(state == null ? R.drawable.button_primary : R.drawable.button);
        toggle.setTextColor(getColor(state == null ? R.color.on_accent : R.color.foreground));

        row(R.id.permissions_dot, R.id.permissions_note, R.id.permissions_button, hasPermissions(),
                "Granted", "Needed to reach the laptop");
        row(R.id.notifications_dot, R.id.notifications_note, R.id.notifications_button,
                getSystemService(NotificationManager.class)
                        .isNotificationListenerAccessGranted(new ComponentName(this, Notifications.class)),
                "Notifications reach the laptop", "Off: the laptop gets none");
        row(R.id.battery_dot, R.id.battery_note, R.id.battery_button,
                getSystemService(PowerManager.class).isIgnoringBatteryOptimizations(getPackageName()),
                "Unrestricted", "The phone may freeze the app");
        row(R.id.paired_dot, R.id.paired_note, 0, PairProvider.key(this) != null,
                "Ready", "Plug in and run phone setup");
    }

    private void row(int dot, int note, int button, boolean ok, String done, String missing) {
        tint(dot, ok ? R.color.good : R.color.bad);
        ((TextView) findViewById(note)).setText(ok ? done : missing);
        if (button != 0) findViewById(button).setVisibility(ok ? View.GONE : View.VISIBLE);
    }

    private void tint(int view, int color) {
        ((ImageView) findViewById(view)).setImageTintList(ColorStateList.valueOf(getColor(color)));
    }

    private boolean hasPermissions() {
        for (String p : NEEDED) {
            if (checkSelfPermission(p) != PackageManager.PERMISSION_GRANTED) return false;
        }
        return true;
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(requestCode, permissions, results);
        if (hasPermissions()) startForegroundService(new Intent(this, CompanionService.class));
        render();
    }
}
