package dev.adaptivevpn.client;

import android.content.Context;
import java.util.Collections;
import java.util.HashSet;
import java.util.Set;

final class VpnPreferences {
    private static final String PREFERENCES = "vpn-settings";
    private static final String EXCLUDED_APPS = "excluded-apps";
    private static final String LIMIT_DIRECT_ROUTES = "limit-direct-routes";

    static Set<String> excludedApps(Context context) {
        Set<String> packages = context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE)
                .getStringSet(EXCLUDED_APPS, Collections.emptySet());
        return new HashSet<>(packages);
    }

    static void saveExcludedApps(Context context, Set<String> packages) {
        context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE).edit()
                .putStringSet(EXCLUDED_APPS, new HashSet<>(packages)).apply();
    }

    static boolean limitDirectRoutes(Context context) {
        return context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE)
                .getBoolean(LIMIT_DIRECT_ROUTES, false);
    }

    static void saveLimitDirectRoutes(Context context, boolean enabled) {
        context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE).edit()
                .putBoolean(LIMIT_DIRECT_ROUTES, enabled).apply();
    }
}
