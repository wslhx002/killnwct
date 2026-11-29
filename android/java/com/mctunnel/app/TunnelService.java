package com.mctunnel.app;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.os.IBinder;
import android.util.Log;

import java.io.BufferedReader;
import java.io.File;
import java.io.InputStreamReader;

/**
 * 前台服务：托管内嵌的 Go 内核进程，保证熄屏 / 切后台后穿透不中断。
 */
public class TunnelService extends Service {
    private static final String TAG = "MCTunnel";
    private static final String CHANNEL_ID = "mctunnel";
    private static final int NOTIFICATION_ID = 1001;

    private Process process;
    private Thread logThread;

    public static void start(Context context) {
        Intent intent = new Intent(context, TunnelService.class);
        if (Build.VERSION.SDK_INT >= 26) {
            context.startForegroundService(intent);
        } else {
            context.startService(intent);
        }
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        createChannel();
        Notification.Builder builder = Build.VERSION.SDK_INT >= 26
                ? new Notification.Builder(this, CHANNEL_ID)
                : new Notification.Builder(this);
        builder.setContentTitle("MCTunnel 正在运行")
                .setContentText("我的世界联机穿透已就绪")
                .setSmallIcon(android.R.drawable.stat_sys_upload)
                .setOngoing(true);
        startForeground(NOTIFICATION_ID, builder.build());

        if (process == null) {
            startKernel();
        }
        return START_STICKY;
    }

    private void startKernel() {
        try {
            File binary = new File(getApplicationInfo().nativeLibraryDir, "libmctunnel.so");
            // 某些设备需要显式赋予执行权限。
            //noinspection ResultOfMethodCallIgnored
            binary.setExecutable(true);

            ProcessBuilder pb = new ProcessBuilder(
                    binary.getAbsolutePath(),
                    "ui",
                    "--addr", "127.0.0.1:8765",
                    "--no-open");
            pb.redirectErrorStream(true);
            process = pb.start();

            logThread = new Thread(new KernelLogger(process));
            logThread.setDaemon(true);
            logThread.start();
            Log.i(TAG, "内核已启动: " + binary.getAbsolutePath());
        } catch (Exception e) {
            Log.e(TAG, "内核启动失败", e);
        }
    }

    private void createChannel() {        if (Build.VERSION.SDK_INT >= 26) {
            NotificationManager nm = getSystemService(NotificationManager.class);
            if (nm != null) {
                NotificationChannel channel = new NotificationChannel(
                        CHANNEL_ID, "MCTunnel", NotificationManager.IMPORTANCE_LOW);
                channel.setDescription("联机穿透运行状态");
                nm.createNotificationChannel(channel);
            }
        }
    }

    private static class KernelLogger implements Runnable {
        private final Process proc;

        KernelLogger(Process proc) {
            this.proc = proc;
        }

        @Override
        public void run() {
            try (BufferedReader reader = new BufferedReader(new InputStreamReader(proc.getInputStream()))) {
                String line;
                while ((line = reader.readLine()) != null) {
                    Log.i(TAG, line);
                }
            } catch (Exception e) {
                Log.w(TAG, "内核日志读取结束", e);
            }
        }
    }

    @Override
    public void onDestroy() {
        if (process != null) {
            process.destroy();
            process = null;
        }
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
