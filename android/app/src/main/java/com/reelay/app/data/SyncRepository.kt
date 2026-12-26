package com.reelay.app.data

import android.content.Context
import android.os.Environment
import android.os.SystemClock
import com.reelay.app.core.ApiClient
import com.reelay.app.core.ApiException
import com.reelay.app.core.CreateUploadRequest
import com.reelay.app.core.LocalMediaEntry
import com.reelay.app.core.MediaReader
import com.reelay.app.core.SecureStore
import com.reelay.app.core.UploadMetadataPayload
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

enum class SyncPhase {
    IDLE,
    HASHING,
    UPLOADING
}

data class SyncProgressState(
    val running: Boolean = false,
    val phase: SyncPhase = SyncPhase.IDLE,
    val currentFile: String = "",
    val completedInRun: Int = 0,
    val totalInRun: Int = 0,
    val uploadedBytes: Long = 0L,
    val totalUploadBytes: Long = 0L,
    val uploadSpeedBytesPerSec: Long = 0L,
    val etaSeconds: Long? = null,
    val runStartedAtMs: Long = 0L,
    val uploadStartedAtMs: Long = 0L,
    val lastError: String? = null
)

data class SyncRunSummary(
    val uploaded: Int,
    val skipped: Int,
    val failed: Int,
    val trashedRemote: Int,
    val message: String
)

const val SYNC_PAUSED_BY_USER = "Paused by user"

class SyncPausedException : RuntimeException(SYNC_PAUSED_BY_USER)

class SyncRepository(
    private val context: Context,
    private val store: SecureStore,
    private val api: ApiClient,
    private val db: AppDatabase
) {
    private val dao = db.mediaSyncDao()
    private val syncMutex = Mutex()

    private val _progress = MutableStateFlow(SyncProgressState())
    val progressFlow: StateFlow<SyncProgressState> = _progress.asStateFlow()

    val countsFlow: Flow<SyncCounts> = dao.observeCounts()
    val failedFlow: Flow<List<MediaSyncEntity>> = dao.observeFailed()

    suspend fun pauseActiveUploads(): Int = withContext(Dispatchers.IO) {
        dao.failActiveUploads(SYNC_PAUSED_BY_USER)
    }

    suspend fun runSync(): SyncRunSummary = withContext(Dispatchers.IO) {
        syncMutex.withLock { runSyncInternal() }
    }

    private fun ensureNotPaused() {
        if (store.currentSettings().syncPaused) throw SyncPausedException()
    }

    private suspend fun runSyncInternal(): SyncRunSummary {
        val session = store.currentSession()
            ?: return SyncRunSummary(0, 0, 0, 0, "Not signed in")
        ensureNotPaused()

        if (!MediaReader.hasMediaReadPermission(context)) {
            val msg = "Media permission not granted"
            store.updateSettings { it.copy(lastSyncMessage = msg) }
            return SyncRunSummary(0, 0, 0, 0, msg)
        }
        if (Environment.getExternalStorageState() != Environment.MEDIA_MOUNTED) {
            val msg = "Storage unmounted; skipping sync safely"
            store.updateSettings { it.copy(lastSyncMessage = msg) }
            return SyncRunSummary(0, 0, 0, 0, msg)
        }

        val settings = store.currentSettings()
        val allLocal = MediaReader.queryAllMedia(context)
        val filteredLocal = if (settings.selectedFolders.isEmpty()) {
            allLocal
        } else {
            allLocal.filter { it.folderLabel in settings.selectedFolders }
        }

        val trackedMap = dao.getAll().associateBy { it.mediaStoreId }
        val localKeysAll = allLocal.mapTo(HashSet()) { it.mediaStoreKey }

        var uploaded = 0
        var skipped = 0
        var failed = 0
        var trashedRemote = 0

        // Identify candidates that are new, modified, or previously incomplete/failed.
        val candidates = filteredLocal.filter { entry ->
            val existing = trackedMap[entry.mediaStoreKey]
            existing == null ||
                existing.uploadState != UploadState.SYNCED ||
                existing.sizeBytes != entry.sizeBytes ||
                existing.dateModified != entry.dateModifiedSec
        }

        val runStartedAtMs = SystemClock.elapsedRealtime()
        _progress.value = SyncProgressState(
            running = true,
            phase = SyncPhase.HASHING,
            totalInRun = candidates.size,
            runStartedAtMs = runStartedAtMs
        )
        val chunkSize = session.chunkSizeBytes.coerceIn(1L * 1024L * 1024L, 25L * 1024L * 1024L)

        try {
            // Compute SHA-256 on candidates (streaming untouched raw bytes via setRequireOriginal)
            // and batch-check existing hashes against the server to skip duplicates instantly.
            // Reuse the stored digest for retries when the file is unchanged; this avoids re-reading
            // large videos or images on every sync while a failed/pending row is still queued.
            val hashedEntries = mutableListOf<Triple<LocalMediaEntry, String, Long>>()
            var hashedCount = 0
            for (entry in candidates) {
                ensureNotPaused()
                hashedCount++
                _progress.value = SyncProgressState(
                    running = true,
                    phase = SyncPhase.HASHING,
                    currentFile = entry.displayName,
                    completedInRun = hashedCount,
                    totalInRun = candidates.size,
                    runStartedAtMs = runStartedAtMs
                )
                try {
                    val existing = trackedMap[entry.mediaStoreKey]
                    val reusable = existing?.takeIf { row ->
                        row.sha256 != null &&
                            row.sizeBytes == entry.sizeBytes &&
                            row.dateModified == entry.dateModifiedSec
                    }
                    val (sha, rawSize) = if (reusable != null) {
                        reusable.sha256!! to reusable.sizeBytes
                    } else {
                        MediaReader.computeSha256(context, entry.contentUri)
                    }
                    ensureNotPaused()
                    val nextState = when {
                        existing == null -> UploadState.PENDING
                        existing.sha256 == sha && existing.uploadState == UploadState.UPLOADING ->
                            UploadState.UPLOADING
                        existing.sha256 == sha && existing.uploadState == UploadState.FAILED ->
                            UploadState.FAILED
                        else -> UploadState.PENDING
                    }
                    val preservedError = if (
                        nextState == UploadState.FAILED && existing?.sha256 == sha
                    ) {
                        existing.lastError
                    } else {
                        null
                    }
                    dao.upsert(
                        (existing ?: MediaSyncEntity(
                            mediaStoreId = entry.mediaStoreKey,
                            sizeBytes = rawSize,
                            dateModified = entry.dateModifiedSec
                        )).copy(
                            sha256 = sha,
                            sizeBytes = rawSize,
                            dateModified = entry.dateModifiedSec,
                            displayName = entry.displayName,
                            mimeType = entry.mimeType,
                            relativePath = entry.relativePath,
                            bucketDisplayName = entry.bucketDisplayName,
                            uploadState = nextState,
                            lastError = preservedError
                        )
                    )
                    hashedEntries.add(Triple(entry, sha, rawSize))
                } catch (e: SyncPausedException) {
                    throw e
                } catch (e: Exception) {
                    failed++
                    dao.upsert(
                        MediaSyncEntity(
                            mediaStoreId = entry.mediaStoreKey,
                            sizeBytes = entry.sizeBytes,
                            dateModified = entry.dateModifiedSec,
                            displayName = entry.displayName,
                            mimeType = entry.mimeType,
                            relativePath = entry.relativePath,
                            bucketDisplayName = entry.bucketDisplayName,
                            uploadState = UploadState.FAILED,
                            lastError = e.message ?: "Read failed"
                        )
                    )
                }
            }

            ensureNotPaused()
            // Batch check hashes in slices of 200 to minimize round-trips.
            val serverExisting = mutableMapOf<String, String>()
            hashedEntries.map { it.second }.distinct().chunked(200).forEach { batch ->
                runCatching { api.checkHashes(batch) }.getOrNull()?.existing?.forEach { (sha, info) ->
                    serverExisting[sha] = info.mediaId
                }
            }
            ensureNotPaused()

            var totalUploadBytes = hashedEntries
                .asSequence()
                .filter { serverExisting[it.second] == null }
                .sumOf { it.third }
            var uploadedBytesTotal = 0L
            val uploadStartedAtMs = SystemClock.elapsedRealtime()
            var processed = 0
            var currentFile = ""
            var uploadSpeedBytesPerSec = 0L
            var etaSeconds: Long? = null

            fun publishUploadProgress() {
                val elapsedMs = (SystemClock.elapsedRealtime() - uploadStartedAtMs).coerceAtLeast(1)
                uploadSpeedBytesPerSec = if (uploadedBytesTotal > 0) {
                    uploadedBytesTotal * 1000 / elapsedMs
                } else {
                    0L
                }
                etaSeconds = if (uploadSpeedBytesPerSec > 0) {
                    (totalUploadBytes - uploadedBytesTotal).coerceAtLeast(0) / uploadSpeedBytesPerSec
                } else {
                    null
                }
                _progress.value = SyncProgressState(
                    running = true,
                    phase = SyncPhase.UPLOADING,
                    currentFile = currentFile,
                    completedInRun = processed,
                    totalInRun = hashedEntries.size,
                    uploadedBytes = uploadedBytesTotal,
                    totalUploadBytes = totalUploadBytes,
                    uploadSpeedBytesPerSec = uploadSpeedBytesPerSec,
                    etaSeconds = etaSeconds,
                    runStartedAtMs = runStartedAtMs,
                    uploadStartedAtMs = uploadStartedAtMs
                )
            }

            publishUploadProgress()
            for ((entry, sha, rawSize) in hashedEntries) {
                ensureNotPaused()
                processed++
                currentFile = entry.displayName
                publishUploadProgress()

                val knownServerId = serverExisting[sha]
                if (knownServerId != null) {
                    dao.markSynced(entry.mediaStoreKey, knownServerId, sha)
                    skipped++
                    continue
                }

                val ok = uploadOne(entry, sha, rawSize, chunkSize) { delta ->
                    uploadedBytesTotal += delta
                    publishUploadProgress()
                }
                if (ok == UploadOutcome.UPLOADED) uploaded++
                else if (ok == UploadOutcome.SKIPPED) {
                    skipped++
                    // A duplicate discovered during session creation consumes no upload bytes.
                    totalUploadBytes = (totalUploadBytes - rawSize).coerceAtLeast(0)
                    publishUploadProgress()
                } else {
                    failed++
                }
            }

            // Delete-propagation: OFF by default and guarded against mass deletion / unmounted storage.
            ensureNotPaused()
            if (settings.deletePropagationEnabled &&
                MediaReader.hasMediaReadPermission(context) &&
                Environment.getExternalStorageState() == Environment.MEDIA_MOUNTED
            ) {
                trashedRemote = propagateDeletesSafely(localKeysAll, allLocal.size)
            }

            val summaryMsg = buildString {
                if (uploaded == 0 && failed == 0 && trashedRemote == 0) {
                    append("Up to date")
                    if (skipped > 0) append(" ($skipped already backed up)")
                } else {
                    append("Uploaded $uploaded")
                    if (skipped > 0) append(", skipped $skipped")
                    if (trashedRemote > 0) append(", trashed $trashedRemote")
                    if (failed > 0) append(", $failed failed")
                }
            }
            store.updateSettings {
                it.copy(
                    lastSyncEpochMs = System.currentTimeMillis(),
                    lastSyncMessage = summaryMsg
                )
            }
            return SyncRunSummary(uploaded, skipped, failed, trashedRemote, summaryMsg)
        } finally {
            _progress.value = SyncProgressState(running = false)
        }
    }

    private enum class UploadOutcome { UPLOADED, SKIPPED, FAILED }

    private suspend fun uploadOne(
        entry: LocalMediaEntry,
        sha256: String,
        rawSize: Long,
        chunkSize: Long,
        onBytesUploaded: (Long) -> Unit
    ): UploadOutcome {
        return try {
            ensureNotPaused()
            val tracked = dao.getById(entry.mediaStoreKey)
            ensureNotPaused()
            dao.markUploading(entry.mediaStoreKey)
            ensureNotPaused()
            var uploadId = tracked?.uploadSessionId
            var offset = tracked?.uploadOffset ?: 0L
            var effectiveChunkSize = chunkSize

            // Try resuming an existing chunked upload session if present.
            if (uploadId != null && tracked?.sha256 == sha256) {
                ensureNotPaused()
                val prog = runCatching { api.getUploadProgress(uploadId) }.getOrNull()
                ensureNotPaused()
                if (prog != null) {
                    offset = prog.receivedOffset
                    effectiveChunkSize = prog.chunkSize.coerceIn(1L * 1024L * 1024L, 25L * 1024L * 1024L)
                } else {
                    uploadId = null
                    offset = 0L
                }
            } else {
                uploadId = null
                offset = 0L
            }

            if (uploadId == null) {
                ensureNotPaused()
                val createResp = api.createUpload(
                    CreateUploadRequest(
                        expectedSize = rawSize,
                        expectedSha256 = sha256,
                        chunkSize = chunkSize,
                        originalFilename = entry.displayName,
                        mimeType = entry.mimeType,
                        metadata = UploadMetadataPayload(
                            relativePath = entry.relativePath.ifBlank { null },
                            bucketDisplayName = entry.bucketDisplayName.ifBlank { null },
                            dateTakenMs = entry.dateTakenMs,
                            dateAddedSec = entry.dateAddedSec,
                            dateModifiedSec = entry.dateModifiedSec.takeIf { it > 0 },
                            width = entry.width,
                            height = entry.height,
                            orientation = entry.orientation,
                            durationMs = entry.durationMs
                        )
                    )
                )
                ensureNotPaused()

                if (createResp.status == "duplicate" || createResp.status == "duplicate_trashed") {
                    ensureNotPaused()
                    val existingId = createResp.media?.id ?: sha256
                    dao.markSynced(entry.mediaStoreKey, existingId, sha256)
                    return UploadOutcome.SKIPPED
                }

                uploadId = createResp.uploadId ?: throw IllegalStateException("Server did not return upload_id")
                offset = createResp.receivedOffset
                effectiveChunkSize = createResp.chunkSize.coerceIn(1L * 1024L * 1024L, 25L * 1024L * 1024L)
                dao.updateUploadProgress(entry.mediaStoreKey, uploadId, offset)
            }

            // Include bytes already present on the server when resuming an upload.
            if (offset > 0) onBytesUploaded(offset)

            var retries = 0
            while (offset < rawSize) {
                val length = minOf(effectiveChunkSize, rawSize - offset)
                ensureNotPaused()
                val nextOffset = api.uploadChunk(uploadId, entry.contentUri, offset, length)
                ensureNotPaused()
                if (nextOffset == offset) {
                    retries++
                    if (retries > 3) throw IllegalStateException("Chunk upload stalled at offset $offset")
                } else {
                    retries = 0
                    val previousOffset = offset
                    offset = nextOffset
                    dao.updateUploadProgress(entry.mediaStoreKey, uploadId, offset)
                    onBytesUploaded(nextOffset - previousOffset)
                }
            }

            ensureNotPaused()
            val media = api.completeUpload(uploadId)
            ensureNotPaused()
            dao.markSynced(entry.mediaStoreKey, media.id, sha256)
            UploadOutcome.UPLOADED
        } catch (e: SyncPausedException) {
            dao.failActiveUpload(entry.mediaStoreKey, SYNC_PAUSED_BY_USER)
            throw e
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiException) {
            // On 422 checksum mismatch, clear stale session so next retry restarts fresh.
            if (e.statusCode == 422 || e.statusCode == 410 || e.statusCode == 404) {
                dao.updateUploadProgress(entry.mediaStoreKey, null, 0L)
            }
            dao.updateState(entry.mediaStoreKey, UploadState.FAILED, e.message)
            UploadOutcome.FAILED
        } catch (e: Exception) {
            dao.updateState(entry.mediaStoreKey, UploadState.FAILED, e.message ?: "Upload failed")
            UploadOutcome.FAILED
        }
    }

    /**
     * Moves items deleted on the phone to server Trash ONLY (never hard deletes).
     * Guards strictly against mass-deletion caused by revoked permissions or unmounted storage.
     */
    private suspend fun propagateDeletesSafely(localKeysAll: Set<String>, localTotalCount: Int): Int {
        val syncedRows = dao.getSynced()
        if (syncedRows.isEmpty()) return 0
        // If MediaStore suddenly looks completely empty, abort safely.
        if (localTotalCount == 0) return 0

        val missing = syncedRows.filter { it.mediaStoreId !in localKeysAll }
        if (missing.isEmpty()) return 0

        // Mass-delete safety threshold: abort if > max(5, 25%) of tracked items disappear in one run.
        val threshold = maxOf(5, (syncedRows.size * 0.25).toInt())
        if (missing.size > threshold) return 0

        val hashes = missing.mapNotNull { it.sha256 }.distinct()
        var trashed = 0
        hashes.chunked(100).forEach { batch ->
            val ok = runCatching { api.trashBySha256(batch) }.isSuccess
            if (ok) {
                trashed += batch.size
            }
        }
        if (trashed > 0) {
            missing.forEach { dao.updateState(it.mediaStoreId, UploadState.TRASHED_REMOTE, null) }
        }
        return trashed
    }
}
