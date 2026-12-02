package dev.adaptivevpn.client;

import android.app.Activity;
import android.content.Intent;
import android.net.VpnService;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

public final class MainActivity extends Activity {
    private static final int PROFILE = 1;
    private static final int VPN_PERMISSION = 2;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private Button importButton;
    private Button connectButton;
    private TextView status;
    private String importMessage;
    private boolean importing;
    private final Runnable refresh = new Runnable() {
        @Override public void run() {
            boolean busy = VpnClientService.isBusy();
            importButton.setEnabled(!busy && !importing);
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
        content.addView(importButton, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        content.addView(connectButton, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        setContentView(content);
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

    private void connect() {
        importMessage = null;
        startForegroundService(new Intent(this, VpnClientService.class));
    }
}
