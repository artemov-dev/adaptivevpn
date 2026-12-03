package dev.adaptivevpn.client;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.net.VpnService;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.InputFilter;
import android.text.InputType;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.EditorInfo;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;

public final class MainActivity extends Activity {
    private static final int PROFILE = 1;
    private static final int VPN_PERMISSION = 2;
    private static final int SCAN = 3;
    private static final int CAMERA_PERMISSION = 4;
    private static final int QR_IMAGE = 5;
    private static final int MAX_INVITATION = 24 * 1024;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private Button importButton;
    private Button invitationButton;
    private Button scanButton;
    private Button connectButton;
    private TextView status;
    private AlertDialog invitationDialog;
    private static String importMessage;
    private static boolean importing;
    private final Runnable refresh = new Runnable() {
        @Override public void run() {
            boolean busy = VpnClientService.isBusy();
            importButton.setEnabled(!busy && !importing);
            invitationButton.setEnabled(!busy && !importing);
            scanButton.setEnabled(!busy && !importing);
            connectButton.setEnabled(!importing && (busy || ProfileStore.active(MainActivity.this) != null));
            connectButton.setText(busy ? "Отключить" : "Подключить");
            status.setText(importMessage == null ? VpnClientService.status() : importMessage);
            handler.postDelayed(this, 500);
        }
    };

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        int padding = Math.round(24 * getResources().getDisplayMetrics().density);
        content.setPadding(padding, padding, padding, padding);
        status = new TextView(this);
        status.setTextSize(18);
        invitationButton = new Button(this);
        invitationButton.setText("Ввести приглашение");
        invitationButton.setOnClickListener(v -> showInvitation(""));
        scanButton = new Button(this);
        scanButton.setText("Открыть QR-код");
        scanButton.setOnClickListener(v -> chooseQrSource());
        importButton = new Button(this);
        importButton.setText("Импортировать профиль");
        importButton.setOnClickListener(v -> {
            Intent picker = new Intent(Intent.ACTION_OPEN_DOCUMENT);
            picker.addCategory(Intent.CATEGORY_OPENABLE);
            picker.setType("application/zip");
            startActivityForResult(picker, PROFILE);
        });
        connectButton = new Button(this);
        connectButton.setOnClickListener(v -> {
            importMessage = null;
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
        content.addView(status);
        content.addView(invitationButton, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        content.addView(scanButton, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        content.addView(importButton, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        content.addView(connectButton, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        setContentView(content);
        if (state == null) {
            openInvitation(getIntent());
        }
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
            importing = true;
            importMessage = "Импорт профиля…";
            new Thread(() -> {
                String message;
                try {
                    ProfileStore.importProfile(getApplicationContext(), result.getData());
                    message = "Профиль готов к подключению";
                } catch (Exception failure) {
                    message = "Ошибка импорта профиля. Проверьте содержимое ZIP.";
                }
                String completion = message;
                runOnUiThread(() -> {
                    importing = false;
                    importMessage = completion;
                });
            }, "avp-profile-import").start();
        }
    }

    @Override public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grants) {
        super.onRequestPermissionsResult(requestCode, permissions, grants);
        if (requestCode == CAMERA_PERMISSION) {
            if (grants.length != 0 && grants[0] == PackageManager.PERMISSION_GRANTED) {
                scan();
            } else {
                importMessage = "Вставьте приглашение или разрешите доступ к камере для сканирования";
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

    private void readQrImage(Uri uri) {
        if (importing || VpnClientService.isBusy()) {
            return;
        }
        importing = true;
        importMessage = "Чтение QR-кода…";
        new Thread(() -> {
            String decoded = QrScanActivity.readImage(getContentResolver(), uri);
            runOnUiThread(() -> {
                importing = false;
                if (decoded == null) {
                    importMessage = "На изображении не найден QR-код приглашения AdaptiveVPN";
                } else {
                    importMessage = null;
                    showInvitation(decoded);
                }
            });
        }, "avp-qr-image").start();
    }

    private void openInvitation(Intent intent) {
        if (intent != null && Intent.ACTION_VIEW.equals(intent.getAction())) {
            String link = intent.getDataString();
            if (link != null && link.startsWith("adaptivevpn://invite#") && link.length() <= MAX_INVITATION) {
                showInvitation(link);
            }
        }
    }

    private void showInvitation(String link) {
        if (importing || VpnClientService.isBusy() || link == null) {
            return;
        }
        if (invitationDialog != null && invitationDialog.isShowing()) {
            return;
        }
        EditText input = new EditText(this);
        input.setSingleLine(true);
        input.setHint("adaptivevpn://invite#…");
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        input.setImeOptions(EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        input.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        input.setSaveEnabled(false);
        input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(MAX_INVITATION)});
        input.setText(link);
        invitationDialog = new AlertDialog.Builder(this).setTitle("Приглашение AdaptiveVPN")
                .setView(input).setNegativeButton("Отмена", null)
                .setPositiveButton("Зарегистрировать", (dialog, button) -> importInvitation(input.getText().toString()))
                .show();
    }

    private void importInvitation(String link) {
        if (importing || VpnClientService.isBusy()) {
            return;
        }
        importing = true;
        importMessage = "Регистрация устройства…";
        new Thread(() -> {
            String message;
            try {
                ProfileStore.importInvitation(getApplicationContext(), link);
                message = "Устройство зарегистрировано. Нажмите «Подключить»";
            } catch (java.io.IOException failure) {
                message = failure.getMessage();
            }
            String completion = message;
            runOnUiThread(() -> {
                importing = false;
                importMessage = completion;
            });
        }, "avp-invitation-import").start();
    }

    private void connect() {
        importMessage = null;
        startForegroundService(new Intent(this, VpnClientService.class));
    }
}
