package dev.adaptivevpn.client;

import android.app.Activity;
import android.content.ContentResolver;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.ImageFormat;
import android.hardware.Camera;
import android.net.Uri;
import android.os.Bundle;
import android.view.SurfaceHolder;
import android.view.SurfaceView;
import android.widget.LinearLayout;
import android.widget.TextView;
import com.google.zxing.BinaryBitmap;
import com.google.zxing.DecodeHintType;
import com.google.zxing.LuminanceSource;
import com.google.zxing.PlanarYUVLuminanceSource;
import com.google.zxing.RGBLuminanceSource;
import com.google.zxing.ReaderException;
import com.google.zxing.common.HybridBinarizer;
import com.google.zxing.qrcode.QRCodeReader;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

@SuppressWarnings("deprecation")
public final class QrScanActivity extends Activity implements SurfaceHolder.Callback {
    static final String INVITATION = "dev.adaptivevpn.client.INVITATION";
    private final ExecutorService decoder = Executors.newSingleThreadExecutor();
    private SurfaceView preview;
    private TextView status;
    private Camera camera;
    private boolean resumed;
    private int width;
    private int height;

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setBackgroundColor(getColor(R.color.brand_background));
        status = new TextView(this);
        status.setTextAppearance(R.style.AdaptiveBody);
        int padding = Math.round(16 * getResources().getDisplayMetrics().density);
        status.setPadding(padding, padding, padding, padding);
        status.setText("Наведите камеру на QR-код приглашения AdaptiveVPN");
        content.addView(status);
        preview = new SurfaceView(this);
        preview.getHolder().addCallback(this);
        content.addView(preview, new LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1));
        setContentView(content);
    }

    @Override protected void onResume() {
        super.onResume();
        resumed = true;
        if (preview.getHolder().getSurface().isValid()) {
            openCamera(preview.getHolder());
        }
    }

    @Override protected void onPause() {
        resumed = false;
        closeCamera();
        super.onPause();
    }

    @Override protected void onDestroy() {
        decoder.shutdownNow();
        super.onDestroy();
    }

    @Override public void surfaceCreated(SurfaceHolder holder) {
        if (resumed) {
            openCamera(holder);
        }
    }

    @Override public void surfaceChanged(SurfaceHolder holder, int format, int surfaceWidth, int surfaceHeight) {}

    @Override public void surfaceDestroyed(SurfaceHolder holder) {
        closeCamera();
    }

    private void openCamera(SurfaceHolder holder) {
        if (camera != null) {
            return;
        }
        try {
            Camera.CameraInfo info = new Camera.CameraInfo();
            int selected = 0;
            for (int id = 0; id < Camera.getNumberOfCameras(); id++) {
                Camera.getCameraInfo(id, info);
                if (info.facing == Camera.CameraInfo.CAMERA_FACING_BACK) {
                    selected = id;
                    break;
                }
            }
            Camera.getCameraInfo(selected, info);
            camera = Camera.open(selected);
            camera.setDisplayOrientation(info.facing == Camera.CameraInfo.CAMERA_FACING_BACK
                    ? info.orientation : (360 - info.orientation) % 360);
            Camera.Parameters settings = camera.getParameters();
            Camera.Size best = settings.getPreviewSize();
            for (Camera.Size candidate : settings.getSupportedPreviewSizes()) {
                if (previewDistance(candidate) < previewDistance(best)) {
                    best = candidate;
                }
            }
            settings.setPreviewSize(best.width, best.height);
            settings.setPreviewFormat(ImageFormat.NV21);
            List<String> focusModes = settings.getSupportedFocusModes();
            if (focusModes != null && focusModes.contains(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE)) {
                settings.setFocusMode(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE);
            }
            camera.setParameters(settings);
            width = best.width;
            height = best.height;
            camera.setPreviewDisplay(holder);
            camera.startPreview();
            camera.setOneShotPreviewCallback(this::readFrame);
        } catch (IOException | RuntimeException failure) {
            closeCamera();
            status.setText("Камера недоступна. Вернитесь назад и вставьте ссылку");
        }
    }

    private static int previewDistance(Camera.Size size) {
        return Math.abs(size.width - 1280) + Math.abs(size.height - 720);
    }

    static String readImage(ContentResolver resolver, Uri uri) {
        byte[] encoded;
        try (InputStream source = resolver.openInputStream(uri)) {
            if (source == null) {
                return null;
            }
            ByteArrayOutputStream buffer = new ByteArrayOutputStream();
            byte[] chunk = new byte[8192];
            for (int count; (count = source.read(chunk)) != -1; ) {
                if (buffer.size() + count > 8 * 1024 * 1024) {
                    return null;
                }
                buffer.write(chunk, 0, count);
            }
            encoded = buffer.toByteArray();
        } catch (IOException | SecurityException failure) {
            return null;
        }
        BitmapFactory.Options options = new BitmapFactory.Options();
        options.inJustDecodeBounds = true;
        BitmapFactory.decodeByteArray(encoded, 0, encoded.length, options);
        int side = Math.max(options.outWidth, options.outHeight);
        if (side <= 0 || side > 8192) {
            return null;
        }
        options.inJustDecodeBounds = false;
        options.inSampleSize = 1;
        while (side / options.inSampleSize > 2048) {
            options.inSampleSize *= 2;
        }
        Bitmap image = BitmapFactory.decodeByteArray(encoded, 0, encoded.length, options);
        if (image == null) {
            return null;
        }
        try {
            int columns = image.getWidth();
            int rows = image.getHeight();
            int[] pixels = new int[columns * rows];
            image.getPixels(pixels, 0, columns, 0, 0, columns, rows);
            String decoded = decodeQr(new RGBLuminanceSource(columns, rows, pixels));
            return decoded != null && decoded.startsWith("adaptivevpn://invite#") ? decoded : null;
        } finally {
            image.recycle();
        }
    }

    private static String decodeQr(LuminanceSource luminance) {
        try {
            return new QRCodeReader().decode(new BinaryBitmap(new HybridBinarizer(luminance)),
                    Collections.singletonMap(DecodeHintType.TRY_HARDER, Boolean.TRUE)).getText();
        } catch (ReaderException failure) {
            return null;
        }
    }

    private void readFrame(byte[] frame, Camera source) {
        if (camera != source) {
            return;
        }
        int frameWidth = width;
        int frameHeight = height;
        decoder.execute(() -> {
            String decoded = null;
            if (frame != null && frame.length >= frameWidth * frameHeight) {
                PlanarYUVLuminanceSource luminance = new PlanarYUVLuminanceSource(
                        frame, frameWidth, frameHeight, 0, 0, frameWidth, frameHeight, false);
                decoded = decodeQr(luminance);
            }
            String link = decoded;
            runOnUiThread(() -> {
                if (camera != source) {
                    return;
                }
                if (link != null && link.startsWith("adaptivevpn://invite#")) {
                    setResult(RESULT_OK, new Intent().putExtra(INVITATION, link));
                    finish();
                } else {
                    if (link != null) {
                        status.setText("Этот QR-код не содержит приглашения AdaptiveVPN");
                    }
                    preview.postDelayed(() -> {
                        if (camera == source) {
                            camera.setOneShotPreviewCallback(this::readFrame);
                        }
                    }, 120);
                }
            });
        });
    }

    private void closeCamera() {
        if (camera != null) {
            Camera source = camera;
            camera = null;
            source.release();
        }
    }
}
