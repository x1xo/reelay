package com.reelay.app.sync

import android.content.Context
import android.provider.MediaStore
import androidx.work.BackoffPolicy
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import com.reelay.app.ReelayApp
import com.reelay.app.core.SyncSettings
import com.reelay.app.data.SyncPausedException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.util.concurrent.TimeUnit

object SyncScheduler {
    const val WATCHER_WORK_NAME = "reelay_media_uri_watcher"
    const val PERIODIC_WORK_NAME = "reelay_periodic_fallback"
    const val MANUAL_WORK_NAME = "reelay_manual_sync"

    fun buildNetworkConstraints(settings: SyncSettings): Constraints.Builder {
        val networkType = if (settings.wifiOnly) NetworkType.UNMETERED else NetworkType.CONNECTED
        return Constraints.Builder()
            .setRequiredNetworkType(networkType)
            .setRequiresCharging(settings.chargingOnly)
    }

    /**
     * Schedules a OneTimeWorkRequest listening to MediaStore ContentUri triggers
     * (Images, Video, and Downloads with triggerForDescendants=true).
     * Never relies on an always-on foreground service or deprecated broadcasts.
     */
    fun enqueueContentWatcher(context: Context, settings: SyncSettings, appendAfterCurrent: Boolean = false) {
        if (settings.syncPaused) return
        val constraints = buildNetworkConstraints(settings)
            .addContentUriTrigger(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, true)
            .addContentUriTrigger(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, true)
            .addContentUriTrigger(MediaStore.Downloads.EXTERNAL_CONTENT_URI, true)
            .setTriggerContentUpdateDelay(5, TimeUnit.SECONDS)
            .setTriggerContentMaxDelay(60, TimeUnit.SECONDS)
            .build()

        val request = OneTimeWorkRequestBuilder<MediaSyncWorker>()
            .setConstraints(constraints)
            .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
            .addTag("watcher")
            .build()

        val policy = if (appendAfterCurrent) {
            ExistingWorkPolicy.APPEND_OR_REPLACE
        } else {
            ExistingWorkPolicy.REPLACE
        }
        WorkManager.getInstance(context).enqueueUniqueWork(WATCHER_WORK_NAME, policy, request)
    }

    /**
     * Schedules a low-frequency periodic fallback sync (every 6 hours) respecting battery constraints.
     */
    fun schedulePeriodicFallback(context: Context, settings: SyncSettings) {
        if (settings.syncPaused) return
        val constraints = buildNetworkConstraints(settings)
            .setRequiresBatteryNotLow(true)
            .build()

        val request = PeriodicWorkRequestBuilder<MediaSyncWorker>(6, TimeUnit.HOURS)
            .setConstraints(constraints)
            .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 15, TimeUnit.MINUTES)
            .addTag("periodic")
            .build()

        WorkManager.getInstance(context).enqueueUniquePeriodicWork(
            PERIODIC_WORK_NAME,
            ExistingPeriodicWorkPolicy.UPDATE,
            request
        )
    }

    fun triggerManualSync(context: Context) {
        val app = context.applicationContext as? ReelayApp
        if (app?.secureStore?.currentSettings()?.syncPaused == true) return
        val constraints = Constraints.Builder()
            .setRequiredNetworkType(NetworkType.CONNECTED)
            .build()
        val request = OneTimeWorkRequestBuilder<MediaSyncWorker>()
            .setConstraints(constraints)
            .addTag("manual")
            .build()
        WorkManager.getInstance(context).enqueueUniqueWork(
            MANUAL_WORK_NAME,
            ExistingWorkPolicy.KEEP,
            request
        )
    }

    fun configureAll(context: Context, settings: SyncSettings) {
        if (settings.syncPaused) {
            cancelAll(context)
            return
        }
        enqueueContentWatcher(context, settings, appendAfterCurrent = false)
        schedulePeriodicFallback(context, settings)
    }

    fun cancelAll(context: Context) {
        val wm = WorkManager.getInstance(context)
        wm.cancelUniqueWork(WATCHER_WORK_NAME)
        wm.cancelUniqueWork(PERIODIC_WORK_NAME)
        wm.cancelUniqueWork(MANUAL_WORK_NAME)
    }
}

class MediaSyncWorker(
    appContext: Context,
    params: WorkerParameters
) : CoroutineWorker(appContext, params) {

    override suspend fun doWork(): Result {
        val app = applicationContext as ReelayApp
        val settings = app.secureStore.currentSettings()
        val isWatcher = tags.contains("watcher")
        val isManual = tags.contains("manual")

        if (app.secureStore.currentSession() == null || settings.syncPaused) {
            return Result.success()
        }

        SyncNotifications.createChannels(applicationContext)
        SyncNotifications.clearResult(applicationContext)

        return coroutineScope {
            var foregroundStarted = false
            runCatching {
                setForeground(
                    SyncNotifications.foregroundInfo(
                        applicationContext,
                        app.syncRepository.progressFlow.value
                    )
                )
            }.onSuccess {
                foregroundStarted = true
            }

            val updater = if (foregroundStarted) {
                launch {
                    while (isActive) {
                        runCatching {
                            setForeground(
                                SyncNotifications.foregroundInfo(
                                    applicationContext,
                                    app.syncRepository.progressFlow.value
                                )
                            )
                        }
                        delay(1000)
                    }
                }
            } else {
                null
            }

            try {
                // Note: do NOT assume triggeredContentUris is non-empty; always diff MediaStore against Room.
                val summary = app.syncRepository.runSync()
                updater?.cancel()
                if (isManual ||
                    summary.uploaded > 0 ||
                    summary.failed > 0 ||
                    summary.trashedRemote > 0
                ) {
                    SyncNotifications.notifyFinished(applicationContext, summary)
                }
                Result.success()
            } catch (e: CancellationException) {
                throw e
            } catch (_: SyncPausedException) {
                Result.success()
            } catch (_: Exception) {
                Result.retry()
            } finally {
                updater?.cancel()
                // Content URI triggers fire only once and cannot be used on periodic work;
                // re-enqueue watcher with APPEND_OR_REPLACE so the running worker isn't self-cancelled.
                if (isWatcher && !app.secureStore.currentSettings().syncPaused) {
                    SyncScheduler.enqueueContentWatcher(
                        applicationContext,
                        settings,
                        appendAfterCurrent = true
                    )
                }
            }
        }
    }
}
