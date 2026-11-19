package com.oceanbluecloud.ugreenconnect.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.IBinder
import android.util.Log
import androidx.core.app.NotificationCompat
import com.oceanbluecloud.ugreenconnect.MainActivity
import com.oceanbluecloud.ugreenconnect.R
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectHostLog
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectHostProcess

class UgreenConnectHostService : Service() {

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        startForeground(NOTIFICATION_ID, buildNotification())
        startHostProcess()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        startHostProcess()
        return START_NOT_STICKY
    }

    private fun startHostProcess() {
        try {
            UgreenConnectHostProcess.ensureRunning(this)
        } catch (throwable: Throwable) {
            Log.e(TAG, "Failed to start mihomo-host", throwable)
            UgreenConnectHostLog.dumpRecentLogs(this)
        }
    }

    override fun onDestroy() {
        UgreenConnectHostProcess.stop()
        super.onDestroy()
    }

    private fun buildNotification(): Notification {
        ensureNotificationChannel()
        val pendingIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.host_service_notification_title))
            .setContentText(getString(R.string.host_service_notification_text))
            .setSmallIcon(R.mipmap.ic_launcher)
            .setContentIntent(pendingIntent)
            .setOngoing(true)
            .build()
    }

    private fun ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) {
            return
        }
        val manager = getSystemService(NotificationManager::class.java) ?: return
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.host_service_channel_name),
            NotificationManager.IMPORTANCE_LOW
        )
        manager.createNotificationChannel(channel)
    }

    companion object {
        private const val TAG = "UgreenConnectHostService"
        private const val CHANNEL_ID = "ugreenconnect_host"
        private const val NOTIFICATION_ID = 1001

        fun start(context: Context) {
            val intent = Intent(context, UgreenConnectHostService::class.java)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
        }

        /**
         * 显式停止 Host 前台服务。`onDestroy()` 会负责停掉原生 host 进程。
         * 适用于"退出应用"动作。
         */
        fun stop(context: Context) {
            val intent = Intent(context, UgreenConnectHostService::class.java)
            context.stopService(intent)
        }
    }
}
