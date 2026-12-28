package dev.breadway.breadpair;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.database.Cursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.util.Base64;
import android.util.Log;

import org.json.JSONObject;

import java.io.FileNotFoundException;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;

/**
 * Receives the link key from `phone pair` over USB, on the standard input of
 * `content write`, so it never appears in a command line or a log. The
 * manifest limits writes to holders of DUMP, which means adb and the system.
 */
public class PairProvider extends ContentProvider {
    private static final String PREFS = "pair";

    static byte[] key(Context c) {
        String s = prefs(c).getString("key", null);
        return s == null ? null : Base64.decode(s, Base64.NO_WRAP);
    }

    static String laptop(Context c) {
        return prefs(c).getString("laptop", null);
    }

    private static SharedPreferences prefs(Context c) {
        return c.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    @Override
    public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        if (!mode.startsWith("w")) throw new FileNotFoundException("write only");
        try {
            ParcelFileDescriptor[] pipe = ParcelFileDescriptor.createPipe();
            new Thread(() -> read(pipe[0]), "breadpair-pair").start();
            return pipe[1];
        } catch (IOException e) {
            throw new FileNotFoundException(e.getMessage());
        }
    }

    private void read(ParcelFileDescriptor fd) {
        try (InputStream in = new ParcelFileDescriptor.AutoCloseInputStream(fd)) {
            JSONObject o = new JSONObject(new String(in.readNBytes(4096), StandardCharsets.UTF_8));
            byte[] key = Base64.decode(o.getString("key"), Base64.NO_WRAP);
            if (key.length != Link.KEY_SIZE) throw new IllegalArgumentException("key has the wrong length");
            prefs(getContext()).edit()
                    .putString("key", Base64.encodeToString(key, Base64.NO_WRAP))
                    .putString("laptop", o.getString("laptop"))
                    .commit();
            Log.i(CompanionService.TAG, "paired");
            getContext().sendBroadcast(new Intent(CompanionService.ACTION_PAIRED).setPackage(getContext().getPackageName()));
        } catch (Exception e) {
            Log.w(CompanionService.TAG, "pairing failed: " + e.getClass().getSimpleName());
        }
    }

    @Override public boolean onCreate() { return true; }
    @Override public String getType(Uri uri) { return null; }
    @Override public Cursor query(Uri u, String[] p, String s, String[] a, String o) { return null; }
    @Override public Uri insert(Uri uri, ContentValues v) { return null; }
    @Override public int delete(Uri uri, String s, String[] a) { return 0; }
    @Override public int update(Uri uri, ContentValues v, String s, String[] a) { return 0; }
}
