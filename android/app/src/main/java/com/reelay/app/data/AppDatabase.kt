package com.reelay.app.data

import androidx.room.ColumnInfo
import androidx.room.Dao
import androidx.room.Database
import androidx.room.Entity
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.PrimaryKey
import androidx.room.Query
import androidx.room.RoomDatabase
import kotlinx.coroutines.flow.Flow

object UploadState {
    const val PENDING = "pending"
    const val UPLOADING = "uploading"
    const val SYNCED = "synced"
    const val FAILED = "failed"
    const val MISSING_LOCAL = "missing_local"
    const val TRASHED_REMOTE = "trashed_remote"
}

@Entity(tableName = "media_sync_state")
data class MediaSyncEntity(
    @PrimaryKey
    @ColumnInfo(name = "media_store_id") val mediaStoreId: String,
    @ColumnInfo(name = "sha256") val sha256: String? = null,
    @ColumnInfo(name = "size_bytes") val sizeBytes: Long,
    @ColumnInfo(name = "date_modified") val dateModified: Long,
    @ColumnInfo(name = "upload_state") val uploadState: String = UploadState.PENDING,
    @ColumnInfo(name = "server_media_id") val serverMediaId: String? = null,
    @ColumnInfo(name = "upload_session_id") val uploadSessionId: String? = null,
    @ColumnInfo(name = "upload_offset") val uploadOffset: Long = 0L,
    @ColumnInfo(name = "display_name") val displayName: String = "",
    @ColumnInfo(name = "mime_type") val mimeType: String = "",
    @ColumnInfo(name = "relative_path") val relativePath: String = "",
    @ColumnInfo(name = "bucket_display_name") val bucketDisplayName: String = "",
    @ColumnInfo(name = "last_error") val lastError: String? = null,
    @ColumnInfo(name = "updated_at_ms") val updatedAtMs: Long = System.currentTimeMillis()
)

data class SyncCounts(
    val synced: Int = 0,
    val pending: Int = 0,
    val uploading: Int = 0,
    val failed: Int = 0
)

@Dao
interface MediaSyncDao {
    @Query("SELECT * FROM media_sync_state")
    suspend fun getAll(): List<MediaSyncEntity>

    @Query("SELECT * FROM media_sync_state WHERE media_store_id = :id LIMIT 1")
    suspend fun getById(id: String): MediaSyncEntity?

    @Query("SELECT * FROM media_sync_state WHERE upload_state = 'synced' AND sha256 IS NOT NULL")
    suspend fun getSynced(): List<MediaSyncEntity>

    @Query("SELECT * FROM media_sync_state WHERE upload_state = 'failed' ORDER BY updated_at_ms DESC")
    fun observeFailed(): Flow<List<MediaSyncEntity>>

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsert(entity: MediaSyncEntity)

    @Query("UPDATE media_sync_state SET upload_state = :state, last_error = :error, updated_at_ms = :now WHERE media_store_id = :id")
    suspend fun updateState(id: String, state: String, error: String?, now: Long = System.currentTimeMillis())

    @Query("UPDATE media_sync_state SET upload_state = 'uploading', last_error = NULL, updated_at_ms = :now WHERE media_store_id = :id")
    suspend fun markUploading(id: String, now: Long = System.currentTimeMillis())

    @Query("""
        UPDATE media_sync_state
        SET upload_state = 'failed',
            last_error = :reason,
            upload_session_id = NULL,
            upload_offset = 0,
            updated_at_ms = :now
        WHERE upload_state = 'uploading'
    """)
    suspend fun failActiveUploads(reason: String, now: Long = System.currentTimeMillis()): Int

    @Query("""
        UPDATE media_sync_state
        SET upload_state = 'failed',
            last_error = :reason,
            upload_session_id = NULL,
            upload_offset = 0,
            updated_at_ms = :now
        WHERE media_store_id = :id AND upload_state = 'uploading'
    """)
    suspend fun failActiveUpload(id: String, reason: String, now: Long = System.currentTimeMillis()): Int

    @Query("UPDATE media_sync_state SET upload_session_id = :sessionId, upload_offset = :offset, upload_state = 'uploading', last_error = NULL, updated_at_ms = :now WHERE media_store_id = :id")
    suspend fun updateUploadProgress(id: String, sessionId: String?, offset: Long, now: Long = System.currentTimeMillis())

    @Query("UPDATE media_sync_state SET sha256 = :sha, size_bytes = :size, date_modified = :mod, updated_at_ms = :now WHERE media_store_id = :id")
    suspend fun updateHash(id: String, sha: String, size: Long, mod: Long, now: Long = System.currentTimeMillis())

    @Query("UPDATE media_sync_state SET upload_state = 'synced', server_media_id = :serverId, sha256 = :sha, upload_session_id = NULL, upload_offset = 0, last_error = NULL, updated_at_ms = :now WHERE media_store_id = :id")
    suspend fun markSynced(id: String, serverId: String, sha: String, now: Long = System.currentTimeMillis())

    @Query("DELETE FROM media_sync_state")
    suspend fun clearAll()

    @Query("""
        SELECT
            COALESCE(SUM(CASE WHEN upload_state = 'synced' THEN 1 ELSE 0 END), 0) AS synced,
            COALESCE(SUM(CASE WHEN upload_state = 'pending' THEN 1 ELSE 0 END), 0) AS pending,
            COALESCE(SUM(CASE WHEN upload_state = 'uploading' THEN 1 ELSE 0 END), 0) AS uploading,
            COALESCE(SUM(CASE WHEN upload_state = 'failed' THEN 1 ELSE 0 END), 0) AS failed
        FROM media_sync_state
    """)
    fun observeCounts(): Flow<SyncCounts>
}

@Database(entities = [MediaSyncEntity::class], version = 1, exportSchema = false)
abstract class AppDatabase : RoomDatabase() {
    abstract fun mediaSyncDao(): MediaSyncDao
}
