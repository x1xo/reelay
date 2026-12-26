package com.reelay.app

import android.app.Application
import androidx.room.Room
import coil.ImageLoader
import coil.ImageLoaderFactory
import com.reelay.app.core.ApiClient
import com.reelay.app.core.SecureStore
import com.reelay.app.data.AppDatabase
import com.reelay.app.data.SyncRepository
import com.reelay.app.sync.SyncNotifications
import com.reelay.app.sync.SyncScheduler

class ReelayApp : Application(), ImageLoaderFactory {

    lateinit var secureStore: SecureStore
        private set
    lateinit var apiClient: ApiClient
        private set
    lateinit var database: AppDatabase
        private set
    lateinit var syncRepository: SyncRepository
        private set

    override fun onCreate() {
        super.onCreate()
        SyncNotifications.createChannels(this)
        secureStore = SecureStore(this)
        apiClient = ApiClient(this, secureStore)
        database = Room.databaseBuilder(
            this,
            AppDatabase::class.java,
            "reelay_sync.db"
        ).fallbackToDestructiveMigration().build()
        syncRepository = SyncRepository(this, secureStore, apiClient, database)

        if (secureStore.currentSession() != null) {
            SyncScheduler.configureAll(this, secureStore.currentSettings())
        }
    }

    // Coil uses the authenticated OkHttp client strictly for displaying lightweight server thumbnails
    // and full-screen gallery previews; originals uploaded from device NEVER pass through Coil or Bitmap APIs.
    override fun newImageLoader(): ImageLoader {
        return ImageLoader.Builder(this)
            .okHttpClient(apiClient.authedClient)
            .crossfade(true)
            .build()
    }
}
