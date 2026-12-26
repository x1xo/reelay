package com.reelay.app.sync

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.SystemClock
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.work.ForegroundInfo
import com.reelay.app.MainActivity
import com.reelay.app.data.SyncPhase
import com.reelay.app.data.SyncProgressState
import com.reelay.app.data.SyncRunSummary
import java.util.Locale

object SyncNotifications {
    private const val CHANNEL_PROGRESS = "reelay_sync_progress"
    private const val CHANNEL_RESULTS = "reelay_sync_results"
    private const val PROGRESS_ID = 4101
    private const val RESULT_ID = 4102

    fun createChannels(context: Context) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val manager = context.getSystemService(NotificationManager::class.java)
        val progress = NotificationChannel(
            CHANNEL_PROGRESS,
            "Backup progress",
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            description = "Ongoing Reelay background backup progress"
            setSound(null, null)
            enableVibration(false)
            setShowBadge(false)
        }
        val results = NotificationChannel(
            CHANNEL_RESULTS,
            "Backup results",
            NotificationManager.IMPORTANCE_DEFAULT
        ).apply {
            description = "Reelay backup completion summaries"
        }
        manager.createNotificationChannels(listOf(progress, results))
    }

    fun foregroundInfo(context: Context, state: SyncProgressState): ForegroundInfo {
        return ForegroundInfo(
            PROGRESS_ID,
            progressNotification(context, state),
            ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
        )
    }

    fun clearResult(context: Context) {
        NotificationManagerCompat.from(context).cancel(RESULT_ID)
    }

    fun notifyFinished(context: Context, summary: SyncRunSummary) {
        val manager = NotificationManagerCompat.from(context)
        if (!manager.areNotificationsEnabled()) return

        val title = when {
            summary.failed > 0 -> "Backup finished with ${summary.failed} failed"
            summary.uploaded > 0 -> "Backup complete"
            else -> "Backup up to date"
        }
        val notification = NotificationCompat.Builder(context, CHANNEL_RESULTS)
            .setSmallIcon(android.R.drawable.stat_sys_upload_done)
            .setContentTitle(title)
            .setContentText(summary.message)
            .setStyle(NotificationCompat.BigTextStyle().bigText(summary.message))
            .setAutoCancel(true)
            .setContentIntent(contentIntent(context))
            .build()
        manager.notify(RESULT_ID, notification)
    }

    private fun progressNotification(
        context: Context,
        state: SyncProgressState
    ): android.app.Notification {
        val elapsedSeconds = if (state.runStartedAtMs > 0) {
            ((SystemClock.elapsedRealtime() - state.runStartedAtMs) / 1000).coerceAtLeast(0)
        } else {
            0
        }

        val title: String
        val contentText: String
        val expandedText: String
        when (state.phase) {
            SyncPhase.HASHING -> {
                title = "Preparing backup"
                contentText = if (state.totalInRun > 0) {
                    "Checking ${state.completedInRun}/${state.totalInRun} files"
                } else {
                    "Checking media..."
                }
                expandedText = buildString {
                    append(contentText)
                    if (state.currentFile.isNotBlank()) append("\n${state.currentFile}")
                    append("\nElapsed ${formatDuration(elapsedSeconds)}")
                }
            }

            SyncPhase.UPLOADING -> {
                title = "Backing up media"
                val speedText = if (state.uploadSpeedBytesPerSec > 0) {
                    formatSpeed(state.uploadSpeedBytesPerSec)
                } else {
                    "Starting upload"
                }
                val timeLeft = state.etaSeconds?.let { "~${formatDuration(it)} left" }
                    ?: "calculating time"
                contentText = "${state.completedInRun}/${state.totalInRun} files · $speedText · $timeLeft"
                expandedText = buildString {
                    append(contentText)
                    if (state.totalUploadBytes > 0) {
                        append(
                            "\n${formatBytes(state.uploadedBytes)} of " +
                                "${formatBytes(state.totalUploadBytes)} uploaded"
                        )
                    }
                    append("\nElapsed ${formatDuration(elapsedSeconds)}")
                    if (state.currentFile.isNotBlank()) append("\n${state.currentFile}")
                }
            }

            else -> {
                title = "Reelay backup"
                contentText = "Starting sync..."
                expandedText = contentText
            }
        }

        val builder = NotificationCompat.Builder(context, CHANNEL_PROGRESS)
            .setSmallIcon(android.R.drawable.stat_sys_upload)
            .setContentTitle(title)
            .setContentText(contentText)
            .setStyle(NotificationCompat.BigTextStyle().bigText(expandedText))
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setCategory(NotificationCompat.CATEGORY_PROGRESS)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .setContentIntent(contentIntent(context))
            .addAction(
                android.R.drawable.ic_media_pause,
                "Pause",
                pauseIntent(context)
            )
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)

        if (state.running) {
            when {
                state.phase == SyncPhase.UPLOADING && state.totalUploadBytes > 0 -> {
                    val progress = (state.uploadedBytes * 1000 / state.totalUploadBytes)
                        .coerceIn(0, 1000)
                        .toInt()
                    builder.setProgress(1000, progress, false)
                }

                state.totalInRun > 0 -> {
                    val progress = (state.completedInRun * 1000L / state.totalInRun)
                        .coerceIn(0, 1000)
                        .toInt()
                    builder.setProgress(1000, progress, false)
                }

                else -> builder.setProgress(0, 0, true)
            }
        } else {
            builder.setProgress(0, 0, true)
        }
        return builder.build()
    }

    private fun contentIntent(context: Context): PendingIntent {
        val intent = Intent(context, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        return PendingIntent.getActivity(
            context,
            0,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
    }

    private fun pauseIntent(context: Context): PendingIntent {
        val intent = Intent(context, SyncPauseReceiver::class.java)
            .setAction(SyncPauseReceiver.ACTION_PAUSE)
        return PendingIntent.getBroadcast(
            context,
            2,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
    }

    private fun formatSpeed(bytesPerSecond: Long): String {
        return "${formatBytes(bytesPerSecond)}/s"
    }

    private fun formatBytes(bytes: Long): String {
        return when {
            bytes < 1024 -> "$bytes B"
            bytes < 1024L * 1024L -> String.format(Locale.US, "%.1f KB", bytes / 1024.0)
            bytes < 1024L * 1024L * 1024L -> String.format(Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0))
            else -> String.format(Locale.US, "%.2f GB", bytes / (1024.0 * 1024.0 * 1024.0))
        }
    }

    private fun formatDuration(seconds: Long): String {
        val s = seconds.coerceAtLeast(0)
        return when {
            s < 60 -> "${s}s"
            s < 3600 -> "${s / 60}m ${s % 60}s"
            else -> "${s / 3600}h ${(s % 3600) / 60}m"
        }
    }
}
