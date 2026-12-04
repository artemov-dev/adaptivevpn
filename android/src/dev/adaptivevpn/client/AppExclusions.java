package dev.adaptivevpn.client;

import android.content.Context;
import java.util.Collections;
import java.util.HashSet;
import java.util.Set;

final class AppExclusions {
    private static final String PREFERENCES = "vpn-settings";
    private static final String KEY = "excluded-apps";

    static Set<String> read(Context context) {
        Set<String> packages = context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE)
                .getStringSet(KEY, Collections.emptySet());
        return new HashSet<>(packages);
    }

    static void save(Context context, Set<String> packages) {
        context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE).edit()
                .putStringSet(KEY, new HashSet<>(packages)).apply();
    }
}
