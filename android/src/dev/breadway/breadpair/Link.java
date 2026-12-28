package dev.breadway.breadpair;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

import javax.crypto.Cipher;
import javax.crypto.Mac;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;

/**
 * The phone's half of the encrypted link. internal/link/link.go describes the
 * protocol. This class uses no Android APIs, so LinkCheck can run on the
 * laptop.
 */
final class Link {
    static final int KEY_SIZE = 32;
    private static final byte VERSION = 2;
    private static final int NONCE_SIZE = 16;
    private static final int HEADER = 9;
    private static final int MAX_MESSAGE = 64 << 10;
    private static final byte HELLO = 1;
    private static final byte SEALED = 2;

    private final byte[] key;
    private final byte[] nonce;
    private SecretKeySpec send;
    private SecretKeySpec recv;
    private long sendN;
    private long recvN;

    private final ByteArrayOutputStream joined = new ByteArrayOutputStream();
    private int nextChunk;

    Link(byte[] key) {
        this(key, new byte[NONCE_SIZE]);
        new SecureRandom().nextBytes(nonce);
    }

    Link(byte[] key, byte[] nonce) {
        if (key.length != KEY_SIZE) throw new IllegalArgumentException("link key has the wrong length");
        this.key = key;
        this.nonce = nonce;
    }

    byte[] hello() {
        return ByteBuffer.allocate(2 + NONCE_SIZE).put(HELLO).put(VERSION).put(nonce).array();
    }

    boolean ready() {
        return recv != null;
    }

    byte[] seal(byte[] plain) throws GeneralSecurityException {
        if (send == null) throw new GeneralSecurityException("no hello from the laptop yet");
        byte[] header = ByteBuffer.allocate(HEADER).put(SEALED).putLong(sendN).array();
        Cipher c = cipher(Cipher.ENCRYPT_MODE, send, sendN, header);
        byte[] body = c.doFinal(plain);
        if (HEADER + body.length > MAX_MESSAGE) throw new GeneralSecurityException("message is too long");
        sendN++;
        return ByteBuffer.allocate(HEADER + body.length).put(header).put(body).array();
    }

    /** Returns null for a hello. Any exception is fatal to the session. */
    byte[] open(byte[] msg) throws GeneralSecurityException {
        if (msg.length == 0) throw new GeneralSecurityException("empty message");
        if (msg[0] == HELLO) {
            handshake(msg);
            return null;
        }
        if (msg[0] != SEALED) throw new GeneralSecurityException("unknown message type " + msg[0]);
        if (recv == null) throw new GeneralSecurityException("sealed message before hello");
        if (msg.length < HEADER) throw new GeneralSecurityException("sealed message is truncated");
        long n = ByteBuffer.wrap(msg, 1, 8).getLong();
        if (n != recvN) throw new GeneralSecurityException("message " + n + " arrived, expected " + recvN);
        Cipher c = cipher(Cipher.DECRYPT_MODE, recv, n, Arrays.copyOf(msg, HEADER));
        byte[] plain = c.doFinal(msg, HEADER, msg.length - HEADER);
        recvN++;
        return plain;
    }

    private void handshake(byte[] msg) throws GeneralSecurityException {
        if (recv != null) throw new GeneralSecurityException("second hello in one session");
        if (msg.length != 2 + NONCE_SIZE) throw new GeneralSecurityException("hello has the wrong length");
        if (msg[1] != VERSION) throw new GeneralSecurityException("laptop speaks link version " + msg[1]);
        byte[] salt = ByteBuffer.allocate(2 * NONCE_SIZE).put(msg, 2, NONCE_SIZE).put(nonce).array();
        recv = derive(salt, "breadpair 2 laptop to phone");
        send = derive(salt, "breadpair 2 phone to laptop");
    }

    /** HKDF-SHA256 with one output block, which is exactly the key size. */
    private SecretKeySpec derive(byte[] salt, String info) throws GeneralSecurityException {
        byte[] prk = hmac(salt, key);
        byte[] text = info.getBytes(StandardCharsets.US_ASCII);
        byte[] block = Arrays.copyOf(text, text.length + 1);
        block[text.length] = 1;
        return new SecretKeySpec(hmac(prk, block), "AES");
    }

    private static byte[] hmac(byte[] key, byte[] data) throws GeneralSecurityException {
        Mac mac = Mac.getInstance("HmacSHA256");
        mac.init(new SecretKeySpec(key, "HmacSHA256"));
        return mac.doFinal(data);
    }

    private static Cipher cipher(int mode, SecretKeySpec key, long n, byte[] aad) throws GeneralSecurityException {
        Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
        c.init(mode, key, new GCMParameterSpec(128, ByteBuffer.allocate(12).putInt(0).putLong(n).array()));
        c.updateAAD(aad);
        return c;
    }

    static List<byte[]> split(byte[] msg, int size) {
        List<byte[]> out = new ArrayList<>();
        int at = 0;
        for (int i = 0; ; i++) {
            int n = Math.min(size - 1, msg.length - at);
            byte[] chunk = new byte[n + 1];
            chunk[0] = (byte) (i & 0x7f);
            System.arraycopy(msg, at, chunk, 1, n);
            at += n;
            out.add(chunk);
            if (at == msg.length) {
                chunk[0] |= (byte) 0x80;
                return out;
            }
        }
    }

    /** Takes one chunk and returns the message once the last chunk is in, or null. */
    byte[] join(byte[] chunk) throws GeneralSecurityException {
        if (chunk.length == 0) throw new GeneralSecurityException("empty chunk");
        if ((chunk[0] & 0x7f) != (nextChunk & 0x7f)) throw new GeneralSecurityException("chunk out of order");
        if (joined.size() + chunk.length - 1 > MAX_MESSAGE) throw new GeneralSecurityException("message is too long");
        joined.write(chunk, 1, chunk.length - 1);
        nextChunk++;
        if ((chunk[0] & 0x80) == 0) return null;
        byte[] msg = joined.toByteArray();
        joined.reset();
        nextChunk = 0;
        return msg;
    }
}
