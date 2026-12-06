package dev.adaptivevpn.client;

import android.content.Context;
import android.content.SharedPreferences;
import android.net.Uri;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Set;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;
import org.json.JSONObject;

final class ProfileStore {
    private static final String PROFILE = "client.json";
    private static final String SERVER_CA = "server-ca.pem";
    private static final String DEVICE_CERT = "device.pem";
    private static final String DEVICE_KEY = "device.key";
    private static final Set<String> FILES = new HashSet<>(Arrays.asList(PROFILE, SERVER_CA, DEVICE_CERT, DEVICE_KEY));
    private static final int MAX_FILE_BYTES = 256 * 1024;
    private static final String ACTIVE = "active";
    private static final String RESUME_MANUAL = "resume_manual";
    private static final String ZIP_PROFILE = "profile-[0-9]+";
    private static final String INVITED_PROFILE = "invite-[0-9a-f]{64}";

    static {
        System.loadLibrary("avp");
    }

    private static native String enrollNative(String link, String directory);

    private static SharedPreferences preferences(Context context) {
        return context.getSharedPreferences("vpn-profile", Context.MODE_PRIVATE);
    }

    static synchronized File active(Context context) {
        String name = preferences(context).getString(ACTIVE, "");
        if (!name.matches(ZIP_PROFILE) && !name.matches(INVITED_PROFILE)) {
            return null;
        }
        File profile = new File(new File(context.getFilesDir(), name), PROFILE);
        return profile.isFile() ? profile : null;
    }

    static synchronized boolean wantsManualResume(Context context) {
        return preferences(context).getBoolean(RESUME_MANUAL, false);
    }

    static synchronized boolean rememberManualResume(Context context, boolean enabled) {
        SharedPreferences.Editor edit = preferences(context).edit();
        if (enabled) {
            edit.putBoolean(RESUME_MANUAL, true);
        } else {
            edit.remove(RESUME_MANUAL);
        }
        return edit.commit();
    }

    static void importInvitation(Context context, String link) throws IOException {
        String result = enrollNative(link, context.getFilesDir().getAbsolutePath());
        if (result != null && result.matches(INVITED_PROFILE)) {
            activate(context, result);
            return;
        }
        switch (result == null ? "failed" : result) {
            case "invalid": throw new IOException("Проверьте ссылку AdaptiveVPN");
            case "expired": throw new IOException("Срок приглашения истёк. Попросите новую ссылку");
            case "denied": throw new IOException("Приглашение просрочено или активировано на другом устройстве");
            case "untrusted": throw new IOException("Сертификат сервера не соответствует приглашению");
            case "unavailable": throw new IOException("Сервер недоступен. Повторите с той же ссылкой");
            default: throw new IOException("Не удалось сохранить профиль. Повторите с той же ссылкой");
        }
    }

    static void importProfile(Context context, Uri uri) throws Exception {
        File candidate = Files.createTempDirectory(context.getFilesDir().toPath(), "profile-").toFile();
        boolean saved = false;
        try {
            InputStream source = context.getContentResolver().openInputStream(uri);
            if (source == null) {
                throw new IOException("Архив профиля недоступен");
            }
            Set<String> entries = new HashSet<>();
            try (ZipInputStream archive = new ZipInputStream(source)) {
                for (ZipEntry entry; (entry = archive.getNextEntry()) != null; archive.closeEntry()) {
                    String name = entry.getName();
                    if (entry.isDirectory() || !FILES.contains(name) || !entries.add(name)) {
                        throw new IOException("Недопустимый файл в архиве профиля");
                    }
                    try (OutputStream output = Files.newOutputStream(new File(candidate, name).toPath())) {
                        byte[] buffer = new byte[8192];
                        int size = 0;
                        for (int count; (count = archive.read(buffer)) != -1; ) {
                            size += count;
                            if (size > MAX_FILE_BYTES) {
                                throw new IOException("Файл профиля слишком большой");
                            }
                            output.write(buffer, 0, count);
                        }
                    }
                }
            }
            if (!entries.equals(FILES)) {
                throw new IOException("В архиве отсутствуют файлы профиля");
            }
            JSONObject json = new JSONObject(new String(Files.readAllBytes(
                    new File(candidate, PROFILE).toPath()), StandardCharsets.UTF_8));
            if (!SERVER_CA.equals(json.optString("server_ca_file"))
                    || !DEVICE_CERT.equals(json.optString("client_cert_file"))
                    || !DEVICE_KEY.equals(json.optString("client_key_file"))) {
                throw new IOException("Пути сертификатов и ключа должны указывать на файлы из архива");
            }
            activate(context, candidate.getName());
            saved = true;
        } finally {
            if (!saved) {
                deleteProfile(candidate);
            }
        }
    }

    private static synchronized void activate(Context context, String name) throws IOException {
        if (VpnClientService.isBusy()) {
            throw new IOException("Отключите VPN перед заменой профиля");
        }
        File previous = active(context);
        if (!preferences(context).edit().putString(ACTIVE, name).remove(RESUME_MANUAL).commit()) {
            throw new IOException("Не удалось сохранить выбранный профиль");
        }
        if (previous != null && previous.getParentFile().getName().matches(ZIP_PROFILE)) {
            deleteProfile(previous.getParentFile());
        }
    }

    private static void deleteProfile(File directory) {
        for (String name : FILES) {
            new File(directory, name).delete();
        }
        new File(directory, "policy.json").delete();
        directory.delete();
    }
}
