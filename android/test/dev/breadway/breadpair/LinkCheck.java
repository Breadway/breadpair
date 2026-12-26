package dev.breadway.breadpair;

import java.util.Arrays;
import java.util.HexFormat;

/**
 * Runs on the laptop: takes the two messages from TestVector in
 * internal/link/link_test.go, opens the first and must produce the second.
 */
public final class LinkCheck {
    public static void main(String[] args) throws Exception {
        byte[] key = new byte[Link.KEY_SIZE];
        for (int i = 0; i < key.length; i++) key[i] = (byte) i;
        byte[] phone = new byte[16];
        Arrays.fill(phone, (byte) 0x22);
        byte[] hello = new byte[18];
        Arrays.fill(hello, (byte) 0x11);
        hello[0] = 1;
        hello[1] = 2;

        Link link = new Link(key, phone);
        check(link.open(hello) == null && link.ready(), "hello");
        byte[] fromLaptop = HexFormat.of().parseHex(args[0]);
        byte[] whole = null;
        for (byte[] chunk : Link.split(fromLaptop, 7)) whole = link.join(chunk);
        check(Arrays.equals(whole, fromLaptop), "chunks");
        check(new String(link.open(whole)).equals("from laptop"), "open");
        check(HexFormat.of().formatHex(link.seal("from phone".getBytes())).equals(args[1]), "seal");
        System.out.println("Link.java matches link.go");
    }

    private static void check(boolean ok, String what) {
        if (!ok) throw new AssertionError(what);
    }
}
