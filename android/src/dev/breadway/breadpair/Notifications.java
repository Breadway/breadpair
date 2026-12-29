package dev.breadway.breadpair;

import android.app.Notification;
import android.app.PendingIntent;
import android.app.RemoteInput;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.os.Bundle;
import android.service.notification.NotificationListenerService;
import android.service.notification.StatusBarNotification;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** Sends the phone's notifications to the laptop. Their text is never logged. */
public class Notifications extends NotificationListenerService {
    private static final int MAX_TEXT = 1000;
    private static volatile Notifications live;

    @Override public void onListenerConnected() {
        live = this;
        replay();
    }
    @Override public void onListenerDisconnected() { live = null; }

    /** Dismisses one notification on the phone, after the laptop did. */
    static void dismiss(String key) {
        Notifications n = live;
        if (n != null) n.cancelNotification(key);
    }

    /**
     * Sends everything still showing, then the list of keys, so the laptop
     * catches up on what was posted or removed while the link was down.
     */
    static void replay() {
        Notifications n = live;
        if (n == null) return;
        StatusBarNotification[] all = n.getActiveNotifications();
        RankingMap ranking = n.getCurrentRanking();
        if (all == null || ranking == null) return;
        JSONArray keys = new JSONArray();
        try {
            for (StatusBarNotification sbn : all) {
                JSONObject m = n.describe(sbn, ranking);
                if (m == null) continue;
                keys.put(sbn.getKey());
                CompanionService.post(m.put("replay", true));
            }
            CompanionService.post(new JSONObject().put("t", "notifications-sync").put("keys", keys));
        } catch (JSONException e) {
            throw new AssertionError(e);
        }
    }

    @Override
    public void onNotificationPosted(StatusBarNotification sbn, RankingMap ranking) {
        JSONObject m = describe(sbn, ranking);
        if (m != null) CompanionService.post(m);
    }

    /** The message for one notification, or null for one that stays on the phone. */
    private JSONObject describe(StatusBarNotification sbn, RankingMap ranking) {
        Notification n = sbn.getNotification();
        int skip = Notification.FLAG_ONGOING_EVENT | Notification.FLAG_FOREGROUND_SERVICE
                | Notification.FLAG_GROUP_SUMMARY | Notification.FLAG_LOCAL_ONLY;
        if ((n.flags & skip) != 0 || sbn.getPackageName().equals(getPackageName())) return null;
        Ranking r = new Ranking();
        // Silent and minimised ones stay on the phone.
        if (ranking.getRanking(sbn.getKey(), r)
                && r.getImportance() < android.app.NotificationManager.IMPORTANCE_DEFAULT) return null;
        Bundle x = n.extras;
        CharSequence text = x.getCharSequence(Notification.EXTRA_BIG_TEXT);
        if (text == null) text = x.getCharSequence(Notification.EXTRA_TEXT);
        String title = cut(x.getCharSequence(Notification.EXTRA_TITLE));
        if (title.isEmpty() && cut(text).isEmpty()) return null;
        JSONArray list = new JSONArray();
        Notification.Action[] acts = n.actions;
        if (acts != null) {
            for (int i = 0; i < acts.length; i++) {
                Notification.Action a = acts[i];
                if (a.actionIntent == null || a.title == null || a.title.length() == 0) continue;
                RemoteInput[] inputs = a.getRemoteInputs();
                try {
                    list.put(new JSONObject()
                            .put("i", i)
                            .put("title", a.title.toString())
                            .put("reply", inputs != null && inputs.length > 0));
                } catch (JSONException e) {
                    throw new AssertionError(e);
                }
            }
        }
        try {
            return new JSONObject()
                    .put("t", "notification")
                    .put("key", sbn.getKey())
                    .put("package", sbn.getPackageName())
                    .put("app", label(sbn.getPackageName()))
                    .put("title", title)
                    .put("text", cut(text))
                    .put("quiet", (n.flags & Notification.FLAG_ONLY_ALERT_ONCE) != 0)
                    .put("hasOpen", n.contentIntent != null)
                    .put("actions", list);
        } catch (JSONException e) {
            throw new AssertionError(e);
        }
    }

    /** Sends the notification's own tap intent, so the phone opens it as if tapped. */
    static void open(String key) {
        Notifications n = live;
        if (n == null) return;
        StatusBarNotification sbn = n.find(key);
        if (sbn == null || sbn.getNotification().contentIntent == null) return;
        try {
            sbn.getNotification().contentIntent.send();
        } catch (PendingIntent.CanceledException e) {
            Log.w(CompanionService.TAG, "notification open was cancelled");
        }
    }

    /** Presses one of the notification's action buttons, with reply text if it takes one. */
    static void action(String key, int index, String reply) {
        Notifications n = live;
        if (n == null) return;
        StatusBarNotification sbn = n.find(key);
        if (sbn == null) return;
        Notification.Action[] acts = sbn.getNotification().actions;
        if (acts == null || index < 0 || index >= acts.length) return;
        Notification.Action a = acts[index];
        if (a.actionIntent == null) return;
        try {
            Intent intent = new Intent();
            RemoteInput[] inputs = a.getRemoteInputs();
            if (inputs != null && inputs.length > 0) {
                Bundle results = new Bundle();
                results.putCharSequence(inputs[0].getResultKey(), reply == null ? "" : reply);
                RemoteInput.addResultsToIntent(inputs, intent, results);
            }
            a.actionIntent.send(n, 0, intent);
        } catch (PendingIntent.CanceledException e) {
            Log.w(CompanionService.TAG, "notification action was cancelled");
        }
    }

    private StatusBarNotification find(String key) {
        StatusBarNotification[] all = getActiveNotifications();
        if (all == null) return null;
        for (StatusBarNotification sbn : all) {
            if (sbn.getKey().equals(key)) return sbn;
        }
        return null;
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
