package com.reelay.app.sync

import android.content.Context
import com.reelay.app.ReelayApp
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

object SyncController {
    private val controlMutex = Mutex()
    private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    fun requestPause(context: Context) {
        appScope.launch { pause(context.applicationContext) }
    }

    fun requestResumeAndStart(context: Context) {
        appScope.launch { resumeAndStart(context.applicationContext) }
    }

    suspend fun pause(context: Context) {
        controlMutex.withLock {
            val app = context.applicationContext as? ReelayApp ?: return@withLock
            app.secureStore.updateSettings { it.copy(syncPaused = true) }
            app.syncRepository.pauseActiveUploads()
            SyncScheduler.cancelAll(context)
        }
    }

    suspend fun resumeAndStart(context: Context) {
        controlMutex.withLock {
            val app = context.applicationContext as? ReelayApp ?: return@withLock
            app.secureStore.updateSettings { it.copy(syncPaused = false) }
            SyncScheduler.configureAll(context, app.secureStore.currentSettings())
            SyncScheduler.triggerManualSync(context)
        }
    }
}
