package dev.adaptivevpn.client;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.net.Uri;
import android.net.VpnService;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import android.text.TextUtils;
import android.view.View;
import android.view.inputmethod.InputMethodManager;
import android.widget.Button;
import android.widget.EditText;
import android.widget.TextView;
import java.text.Collator;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

public final class MainActivity extends Activity {
    private static final int PROFILE = 1;
    private static final int VPN_PERMISSION = 2;
    private static final int SCAN = 3;
    private static final int CAMERA_PERMISSION = 4;
    private static final int QR_IMAGE = 5;
    private static final String ADD_CONNECTION = "addConnection";
    private static final String INVITATION_PREFIX = "adaptivevpn://invite#";
    private static final Pattern INVITATION_PAYLOAD = Pattern.compile("[A-Za-z0-9_-]+");
    private static final int MAX_INVITATION = 24 * 1024;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private View home;
    private View addScreen;
    private Button addButton;
    private Button pasteButton;
    private Button continueButton;
    private Button importButton;
    private Button scanButton;
    private Button connectButton;
    private Button appExclusionsButton;
    private EditText invitationInput;
    private TextView status;
    private TextView homeNotice;
    private TextView addStatus;
    private static String importMessage;
    private static boolean importing;
    private static boolean profileAdded;
    private static String decodedInvitation;
    private final Runnable refresh = new Runnable() {
        @Override public void run() {
            updateControls();
            handler.postDelayed(this, 500);
        }
    };

    private void updateControls() {
        if (profileAdded && isAddingConnection()) {
            setAddingConnection(false);
        }
        if (decodedInvitation != null && isAddingConnection()) {
            fillInvitation(decodedInvitation);
            decodedInvitation = null;
        }
        boolean busy = VpnClientService.isBusy();
        boolean systemManaged = VpnClientService.isSystemManaged();
        boolean canImport = !busy && !importing;
        boolean hasProfile = canImport && ProfileStore.active(this) != null;
        addButton.setEnabled(canImport);
        addButton.setActivated(canImport && !hasProfile);
        pasteButton.setEnabled(canImport);
        continueButton.setEnabled(canImport);
        importButton.setEnabled(canImport);
        scanButton.setEnabled(canImport);
        invitationInput.setEnabled(canImport);
        appExclusionsButton.setEnabled(!importing);
        connectButton.setEnabled(!importing && (systemManaged || busy || hasProfile));
        connectButton.setActivated(hasProfile);
        updateText(connectButton, getText(systemManaged ? R.string.vpn_settings : busy ? R.string.disconnect : R.string.connect));
        updateText(status, VpnClientService.status());

        CharSequence notice = importMessage;
        if (notice == null && canImport && !hasProfile) {
            notice = getText(R.string.add_connection_hint);
        }
        if (notice == null && VpnClientService.isBlockingBypass()) {
            notice = getText(R.string.vpn_lockdown_notice);
        }
        updateNotice(homeNotice, notice);
        updateNotice(addStatus, importMessage);
    }

    private static void updateText(TextView view, CharSequence text) {
        if (!TextUtils.equals(view.getText(), text)) {
            view.setText(text);
        }
    }

    private static void updateNotice(TextView view, CharSequence text) {
        updateText(view, text == null ? "" : text);
        view.setVisibility(TextUtils.isEmpty(text) ? View.GONE : View.VISIBLE);
    }

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        setContentView(R.layout.activity_main);
        home = findViewById(R.id.home);
        addScreen = findViewById(R.id.add_screen);
        status = findViewById(R.id.connection_status);
        homeNotice = findViewById(R.id.home_notice);
        addStatus = findViewById(R.id.add_status);
        invitationInput = findViewById(R.id.invitation_input);
        addButton = findViewById(R.id.add_connection);
        pasteButton = findViewById(R.id.paste);
        continueButton = findViewById(R.id.continue_setup);
        scanButton = findViewById(R.id.open_qr);
        importButton = findViewById(R.id.import_profile);
        connectButton = findViewById(R.id.connect);
        appExclusionsButton = findViewById(R.id.app_exclusions);

        findViewById(R.id.back).setOnClickListener(v -> closeAddConnection());
        addButton.setOnClickListener(v -> openAddConnection());
        pasteButton.setOnClickListener(v -> pasteInvitation());
        continueButton.setOnClickListener(v -> submitInvitation());
        continueButton.setActivated(true);
        scanButton.setOnClickListener(v -> chooseQrSource());
        importButton.setOnClickListener(v -> chooseProfile());
        appExclusionsButton.setOnClickListener(v -> chooseExcludedApps());
        findViewById(R.id.route_mode).setOnClickListener(v -> chooseRouteMode());
        connectButton.setOnClickListener(v -> {
            importMessage = null;
            if (VpnClientService.isSystemManaged()) {
                startActivity(new Intent(Settings.ACTION_VPN_SETTINGS));
                return;
            }
            if (VpnClientService.isBusy()) {
                startService(new Intent(this, VpnClientService.class).setAction(VpnClientService.STOP));
                return;
            }
            Intent permission = VpnService.prepare(this);
            if (permission == null) {
                connect();
            } else {
                startActivityForResult(permission, VPN_PERMISSION);
            }
        });
        setAddingConnection(state != null && state.getBoolean(ADD_CONNECTION));
        updateControls();
        if (state == null) {
            openInvitation(getIntent());
        }
    }

    private void chooseExcludedApps() {
        PackageManager manager = getPackageManager();
        Intent launcher = new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER);
        Map<String, String> labels = new HashMap<>();
        for (ResolveInfo activity : manager.queryIntentActivities(launcher, PackageManager.ResolveInfoFlags.of(0))) {
            String name = activity.activityInfo.packageName;
            if (!getPackageName().equals(name)) {
                labels.putIfAbsent(name, activity.activityInfo.applicationInfo.loadLabel(manager).toString());
            }
        }
        if (labels.isEmpty()) {
            showNotice(getString(R.string.no_apps_to_exclude));
            return;
        }
        List<String> packages = new ArrayList<>(labels.keySet());
        packages.sort(Comparator.comparing((String name) -> labels.get(name), Collator.getInstance())
                .thenComparing(Comparator.naturalOrder()));
        Set<String> selected = VpnPreferences.excludedApps(this);
        String[] choices = new String[packages.size()];
        boolean[] checked = new boolean[packages.size()];
        for (int i = 0; i < packages.size(); i++) {
            String name = packages.get(i);
            choices[i] = labels.get(name) + "\n" + name;
            checked[i] = selected.contains(name);
        }
        new AlertDialog.Builder(this).setTitle(R.string.app_exclusions)
                .setMultiChoiceItems(choices, checked, (dialog, position, enabled) -> {
                    if (enabled) {
                        selected.add(packages.get(position));
                    } else {
                        selected.remove(packages.get(position));
                    }
                })
                .setNegativeButton(android.R.string.cancel, null)
                .setPositiveButton(R.string.save_app_exclusions, (dialog, button) -> {
                    VpnPreferences.saveExcludedApps(this, selected);
                    int message = R.string.app_exclusions_saved;
                    if (VpnClientService.isBusy()) {
                        message = VpnClientService.isSystemManaged()
                                ? R.string.app_exclusions_reconnect_managed : R.string.app_exclusions_reconnect;
                    }
                    showNotice(getString(message));
                })
                .show();
    }

    private void chooseRouteMode() {
        boolean limited = VpnPreferences.limitDirectRoutes(this);
        String[] choices = {
                getString(R.string.route_mode_full),
                getString(R.string.route_mode_compat, VpnClientService.COMPAT_DIRECT_ROUTE_LIMIT)
        };
        new AlertDialog.Builder(this).setTitle(R.string.route_mode)
                .setSingleChoiceItems(choices, limited ? 1 : 0, null)
                .setNegativeButton(android.R.string.cancel, null)
                .setPositiveButton(R.string.save_app_exclusions, (dialog, button) -> {
                    boolean enabled = ((AlertDialog) dialog).getListView().getCheckedItemPosition() == 1;
                    if (enabled != limited) {
                        VpnPreferences.saveLimitDirectRoutes(this, enabled);
                        showNotice(getString(VpnClientService.isBusy()
                                ? R.string.route_mode_reconnect : R.string.route_mode_saved));
                    }
                })
                .show();
    }

    private boolean isAddingConnection() {
        return addScreen.getVisibility() == View.VISIBLE;
    }

    private void setAddingConnection(boolean adding) {
        boolean wasAdding = isAddingConnection();
        addScreen.setVisibility(adding ? View.VISIBLE : View.GONE);
        home.setVisibility(adding ? View.GONE : View.VISIBLE);
        if (wasAdding && !adding) {
            getSystemService(InputMethodManager.class).hideSoftInputFromWindow(invitationInput.getWindowToken(), 0);
            invitationInput.setText("");
        }
    }

    private void openAddConnection() {
        profileAdded = false;
        importMessage = null;
        setAddingConnection(true);
        updateControls();
    }

    private void closeAddConnection() {
        if (!importing) {
            importMessage = null;
            decodedInvitation = null;
            setAddingConnection(false);
            updateControls();
        }
    }

    @Override public void onBackPressed() {
        if (isAddingConnection()) {
            closeAddConnection();
        } else {
            super.onBackPressed();
        }
    }

    @Override protected void onSaveInstanceState(Bundle state) {
        super.onSaveInstanceState(state);
        state.putBoolean(ADD_CONNECTION, isAddingConnection());
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        openInvitation(intent);
    }

    @Override protected void onResume() {
        super.onResume();
        handler.post(refresh);
    }

    @Override protected void onPause() {
        handler.removeCallbacks(refresh);
        super.onPause();
    }

    @Override protected void onActivityResult(int requestCode, int resultCode, Intent result) {
        super.onActivityResult(requestCode, resultCode, result);
        if (requestCode == VPN_PERMISSION) {
            if (resultCode == RESULT_OK) {
                connect();
            } else {
                importMessage = "Android не предоставил разрешение на VPN";
            }
        }
        if (requestCode == SCAN && resultCode == RESULT_OK && result != null) {
            showInvitation(result.getStringExtra(QrScanActivity.INVITATION));
        }
        if (requestCode == QR_IMAGE && resultCode == RESULT_OK && result != null && result.getData() != null) {
            readQrImage(result.getData());
        }
        if (requestCode == PROFILE && resultCode == RESULT_OK && result != null && result.getData() != null) {
            importProfile(result.getData());
        }
    }

    @Override public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grants) {
        super.onRequestPermissionsResult(requestCode, permissions, grants);
        if (requestCode == CAMERA_PERMISSION) {
            if (grants.length != 0 && grants[0] == PackageManager.PERMISSION_GRANTED) {
                scan();
            } else {
                importMessage = "Вставьте приглашение или разрешите доступ к камере для сканирования";
                updateControls();
            }
        }
    }

    private void scan() {
        startActivityForResult(new Intent(this, QrScanActivity.class), SCAN);
    }

    private void chooseQrSource() {
        if (!getPackageManager().hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)) {
            chooseQrImage();
            return;
        }
        new AlertDialog.Builder(this).setTitle("Открыть QR-код")
                .setItems(new String[]{"Сканировать камерой", "Выбрать изображение"}, (dialog, selected) -> {
                    if (selected == 1) {
                        chooseQrImage();
                    } else if (checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
                        scan();
                    } else {
                        requestPermissions(new String[]{Manifest.permission.CAMERA}, CAMERA_PERMISSION);
                    }
                }).show();
    }

    private void chooseQrImage() {
        Intent picker = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("image/*");
        startActivityForResult(picker, QR_IMAGE);
    }

    private void chooseProfile() {
        Intent picker = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("application/zip");
        startActivityForResult(picker, PROFILE);
    }

    private void importProfile(Uri uri) {
        if (importing || VpnClientService.isBusy()) {
            return;
        }
        importing = true;
        importMessage = "Импорт профиля…";
        updateControls();
        new Thread(() -> {
            try {
                ProfileStore.importProfile(getApplicationContext(), uri);
                completeImport("Профиль готов к подключению", true);
            } catch (Exception failure) {
                completeImport("Ошибка импорта профиля. Проверьте содержимое ZIP.", false);
            }
        }, "avp-profile-import").start();
    }

    private void readQrImage(Uri uri) {
        if (importing || VpnClientService.isBusy()) {
            return;
        }
        importing = true;
        importMessage = "Чтение QR-кода…";
        updateControls();
        new Thread(() -> {
            String decoded = QrScanActivity.readImage(getContentResolver(), uri);
            handler.post(() -> {
                importing = false;
                String link = decoded == null ? "" : decoded.trim();
                if (!isInvitationLink(link)) {
                    importMessage = "На изображении не найден QR-код приглашения AdaptiveVPN";
                    return;
                }
                importMessage = null;
                decodedInvitation = link;
            });
        }, "avp-qr-image").start();
    }

    private void openInvitation(Intent intent) {
        if (intent != null && Intent.ACTION_VIEW.equals(intent.getAction())) {
            showInvitation(intent.getDataString());
        }
    }

    private void pasteInvitation() {
        String link = readClipboardText();
        if (!isInvitationLink(link)) {
            showNotice(link.isEmpty() ? "Буфер обмена пуст. Скопируйте ссылку-приглашение"
                    : "Скопируйте полную ссылку-приглашение AdaptiveVPN");
            return;
        }
        fillInvitation(link);
        showNotice(null);
    }

    private void fillInvitation(String link) {
        invitationInput.setText(link);
        invitationInput.setSelection(0);
    }

    private void submitInvitation() {
        String link = invitationInput.getText().toString().trim();
        if (!isInvitationLink(link)) {
            showNotice(link.isEmpty() ? "Введите ссылку-приглашение"
                    : "Проверьте ссылку-приглашение AdaptiveVPN");
            return;
        }
        getSystemService(InputMethodManager.class).hideSoftInputFromWindow(invitationInput.getWindowToken(), 0);
        importInvitation(link);
    }

    private String readClipboardText() {
        ClipboardManager clipboard = getSystemService(ClipboardManager.class);
        ClipData clip = clipboard == null ? null : clipboard.getPrimaryClip();
        if (clip == null || clip.getItemCount() == 0) {
            return "";
        }
        ClipData.Item item = clip.getItemAt(0);
        CharSequence text = item.getText();
        Uri uri = item.getUri();
        if (text == null && uri != null) {
            text = uri.toString();
        }
        return text == null ? "" : text.toString().trim();
    }

    private static boolean isInvitationLink(String link) {
        return link.length() <= MAX_INVITATION && link.startsWith(INVITATION_PREFIX)
                && INVITATION_PAYLOAD.matcher(link).region(INVITATION_PREFIX.length(), link.length()).matches();
    }

    private void showInvitation(String value) {
        if (importing || VpnClientService.isBusy()) {
            return;
        }
        openAddConnection();
        String link = value == null ? "" : value.trim();
        if (!isInvitationLink(link)) {
            showNotice("Проверьте ссылку-приглашение AdaptiveVPN");
            return;
        }
        fillInvitation(link);
    }

    private void showNotice(String message) {
        importMessage = message;
        updateControls();
    }

    private void importInvitation(String link) {
        if (importing || VpnClientService.isBusy()) {
            return;
        }
        importing = true;
        importMessage = "Регистрация устройства…";
        updateControls();
        new Thread(() -> {
            try {
                ProfileStore.importInvitation(getApplicationContext(), link);
                completeImport("Устройство зарегистрировано. Нажмите «Подключить»", true);
            } catch (java.io.IOException failure) {
                completeImport(failure.getMessage(), false);
            }
        }, "avp-invitation-import").start();
    }

    private void completeImport(String message, boolean success) {
        handler.post(() -> {
            importing = false;
            importMessage = message;
            profileAdded = success;
        });
    }

    private void connect() {
        importMessage = null;
        startForegroundService(new Intent(this, VpnClientService.class).setAction(VpnClientService.START));
    }
}
