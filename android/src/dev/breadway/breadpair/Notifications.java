package dev.breadway.breadpair;

import android.app.Notification;
import android.content.pm.PackageManager;
import android.os.Bundle;
import android.service.notification.NotificationListenerService;
import android.service.notification.StatusBarNotification;

import org.json.JSONException;
import org.json.JSONObject;

/** Sends the phone's notifications to the laptop. Their text is never logged. */
public class Notifications extends NotificationListenerService {
    private static final int MAX_TEXT = 1000;
    private static volatile Notifications live;

    @Override public void onListenerConnected() { live = this; }
    @Override public void onListenerDisconnected() { live = null; }

    /** Dismisses one notification on the phone, after the laptop did. */
    static void dismiss(String key) {
        Notifications n = live;
        if (n != null) n.cancelNotification(key);
    }

    @Override
    public void onNotificationPosted(StatusBarNotification sbn, RankingMap ranking) {
        Notification n = sbn.getNotification();
        int skip = Notification.FLAG_ONGOING_EVENT | Notification.FLAG_FOREGROUND_SERVICE
                | Notification.FLAG_GROUP_SUMMARY | Notification.FLAG_LOCAL_ONLY;
        if ((n.flags & skip) != 0 || sbn.getPackageName().equals(getPackageName())) return;
        Ranking r = new Ranking();
        // Silent and minimised ones stay on the phone.
        if (ranking.getRanking(sbn.getKey(), r)
                && r.getImportance() < android.app.NotificationManager.IMPORTANCE_DEFAULT) return;
        Bundle x = n.extras;
        CharSequence text = x.getCharSequence(Notification.EXTRA_BIG_TEXT);
        if (text == null) text = x.getCharSequence(Notification.EXTRA_TEXT);
        String title = cut(x.getCharSequence(Notification.EXTRA_TITLE));
        if (title.isEmpty() && cut(text).isEmpty()) return;
        try {
            CompanionService.post(new JSONObject()
                    .put("t", "notification")
                    .put("key", sbn.getKey())
                    .put("package", sbn.getPackageName())
                    .put("app", label(sbn.getPackageName()))
                    .put("title", title)
                    .put("text", cut(text))
                    .put("quiet", (n.flags & Notification.FLAG_ONLY_ALERT_ONCE) != 0));
        } catch (JSONException e) {
            throw new AssertionError(e);
        }
    }

    @Override
    public void onNotificationRemoved(StatusBarNotification sbn) {
        try {
            CompanionService.post(new JSONObject().put("t", "notification-removed").put("key", sbn.getKey()));
        } catch (JSONException e) {
            throw new AssertionError(e);
        }
    }

    private String label(String pkg) {
        PackageManager pm = getPackageManager();
        try {
            return pm.getApplicationLabel(pm.getApplicationInfo(pkg, 0)).toString();
        } catch (PackageManager.NameNotFoundException e) {
            return pkg;
        }
    }

    private static String cut(CharSequence s) {
        if (s == null) return "";
        return s.length() > MAX_TEXT ? s.subSequence(0, MAX_TEXT) + "..." : s.toString();
    }
}
