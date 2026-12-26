package com.reelay.app.core

import android.content.Context
import android.net.Uri
import android.os.Build
import com.reelay.app.BuildConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import kotlinx.serialization.json.add
import okhttp3.Authenticator
import okhttp3.Interceptor
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.Route
import okio.BufferedSink
import java.io.IOException
import java.util.concurrent.TimeUnit

private const val BULK_ID_BATCH_SIZE = 200

class ApiException(val statusCode: Int, val code: String, override val message: String) : IOException(message)

/**
 * HTTPS is required for all builds. Debug builds additionally permit plain HTTP
 * only for local/private hosts so development against a LAN server is possible.
 */
fun isAllowedServerBaseUrl(raw: String): Boolean {
    val trimmed = raw.trim().trimEnd('/')
    if (trimmed.isEmpty()) return false
    if (trimmed.startsWith("https://", ignoreCase = true)) {
        return Uri.parse(trimmed).host?.isNotBlank() == true
    }
    if (!BuildConfig.DEBUG || !trimmed.startsWith("http://", ignoreCase = true)) {
        return false
    }
    val host = Uri.parse(trimmed).host?.lowercase() ?: return false
    return isLocalServerHost(host)
}

private fun isLocalServerHost(host: String): Boolean {
    val normalized = host.removePrefix("[").removeSuffix("]")
    if (normalized == "localhost" || normalized == "::1") return true
    if (normalized.endsWith(".local") ||
        normalized.endsWith(".lan") ||
        normalized.endsWith(".home") ||
        normalized.endsWith(".internal")
    ) {
        return true
    }
    if (normalized.contains(':')) {
        return normalized.startsWith("fe80:") ||
            normalized.startsWith("fc") ||
            normalized.startsWith("fd")
    }
    if (!normalized.contains('.')) return true
    val parts = normalized.split('.')
    if (parts.size != 4) return false
    val octets = parts.map { it.toIntOrNull() ?: return false }
    if (octets.any { it !in 0..255 }) return false
    return when (octets[0]) {
        10, 127 -> true
        169 -> octets[1] == 254
        172 -> octets[1] in 16..31
        192 -> octets[1] == 168
        else -> false
    }
}

class ApiClient(private val context: Context, private val store: SecureStore) {

    val json = Json {
        ignoreUnknownKeys = true
        encodeDefaults = true
        explicitNulls = false
    }

    private val jsonMediaType = "application/json; charset=utf-8".toMediaType()
    private val chunkMediaType = "application/offset+octet-stream".toMediaType()
    private val refreshMutex = Mutex()

    // Unauthenticated client used for QR exchange, password login, and token refresh.
    private val baseClient: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(60, TimeUnit.SECONDS)
        .writeTimeout(120, TimeUnit.SECONDS)
        .build()

    // Authenticated client with single-flight refresh rotation (safe for Coil + ExoPlayer + API calls).
    val authedClient: OkHttpClient = baseClient.newBuilder()
        .addInterceptor(Interceptor { chain ->
            val session = store.currentSession()
            val req = if (session != null && chain.request().header("Authorization") == null) {
                chain.request().newBuilder()
                    .header("Authorization", "Bearer ${session.accessToken}")
                    .build()
            } else {
                chain.request()
            }
            chain.proceed(req)
        })
        .authenticator(Authenticator { _: Route?, response: Response ->
            if (responseCount(response) >= 2) return@Authenticator null
            val path = response.request.url.encodedPath
            if (path.contains("/auth/")) return@Authenticator null

            val failedToken = response.request.header("Authorization")?.removePrefix("Bearer ")
            val refreshed = kotlinx.coroutines.runBlocking {
                refreshIfNeeded(failedToken)
            } ?: return@Authenticator null

            response.request.newBuilder()
                .header("Authorization", "Bearer ${refreshed.accessToken}")
                .build()
        })
        .build()

    fun requireAllowedBaseUrl(raw: String): String {
        val trimmed = raw.trim().trimEnd('/')
        require(isAllowedServerBaseUrl(trimmed)) {
            if (BuildConfig.DEBUG) {
                "Server URL must use HTTPS, or a local http:// address in this debug build"
            } else {
                "Server URL must use HTTPS (e.g. https://photos.example.com)"
            }
        }
        return trimmed
    }

    fun deviceName(): String = "${Build.MANUFACTURER} ${Build.MODEL}".trim().ifBlank { "Android device" }

    fun mediaThumbnailUrl(mediaId: String): String {
        val base = store.currentSession()?.serverUrl ?: ""
        return "$base/api/v1/media/$mediaId/thumbnail"
    }

    fun mediaOriginalUrl(mediaId: String): String {
        val base = store.currentSession()?.serverUrl ?: ""
        return "$base/api/v1/media/$mediaId/original"
    }

    suspend fun exchangeQr(serverUrl: String, token: String): StoredSession = withContext(Dispatchers.IO) {
        val base = requireAllowedBaseUrl(serverUrl)
        val body = buildJsonObject {
            put("token", token)
            put("device_name", deviceName())
            put("app_version", BuildConfig.VERSION_NAME)
        }.toString().toRequestBody(jsonMediaType)

        val req = Request.Builder().url("$base/api/v1/auth/qr/exchange").post(body).build()
        val pair = executeDecode<TokenPairResponse>(baseClient, req)
        persistSession(base, pair).also {
            fetchAndUpdateChunkSize()
        }
    }

    suspend fun loginWithPassword(serverUrl: String, email: String, password: String): StoredSession = withContext(Dispatchers.IO) {
        val base = requireAllowedBaseUrl(serverUrl)
        val body = buildJsonObject {
            put("email", email.trim())
            put("password", password)
            put("device_name", deviceName())
            put("app_version", BuildConfig.VERSION_NAME)
        }.toString().toRequestBody(jsonMediaType)

        val req = Request.Builder().url("$base/api/v1/auth/login").post(body).build()
        val pair = executeDecode<TokenPairResponse>(baseClient, req)
        persistSession(base, pair).also {
            fetchAndUpdateChunkSize()
        }
    }

    suspend fun logout() = withContext(Dispatchers.IO) {
        val session = store.currentSession() ?: return@withContext
        runCatching {
            val req = Request.Builder()
                .url("${session.serverUrl}/api/v1/auth/logout")
                .post("{}".toRequestBody(jsonMediaType))
                .build()
            authedClient.newCall(req).execute().close()
        }
        store.clearSession()
    }

    suspend fun getMe(): MeResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder().url("$base/api/v1/me").get().build()
        executeDecode<MeResponse>(authedClient, req).also { me ->
            store.currentSession()?.let { s ->
                store.saveSession(
                    s.copy(
                        displayName = me.user.displayName,
                        email = me.user.email,
                        role = me.user.role,
                        chunkSizeBytes = me.chunkSize.coerceIn(1L * 1024 * 1024, 25L * 1024 * 1024)
                    )
                )
            }
        }
    }

    private suspend fun fetchAndUpdateChunkSize() {
        runCatching { getMe() }
    }

    // ---- Chunked Resumable Upload API ----

    suspend fun createUpload(reqDto: CreateUploadRequest): CreateUploadResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = json.encodeToString(reqDto).toRequestBody(jsonMediaType)
        val req = Request.Builder().url("$base/api/v1/uploads").post(body).build()
        executeDecode(authedClient, req)
    }

    suspend fun getUploadProgress(uploadId: String): UploadProgressResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder().url("$base/api/v1/uploads/$uploadId").get().build()
        executeDecode(authedClient, req)
    }

    /**
     * Streams a raw untouched slice [offset, offset + length) directly from MediaStore.setRequireOriginal(uri)
     * into the HTTP PATCH body. Never buffers the full file in memory and never touches metadata.
     */
    suspend fun uploadChunk(uploadId: String, uri: Uri, offset: Long, length: Long): Long = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = object : RequestBody() {
            override fun contentType() = chunkMediaType
            override fun contentLength(): Long = length
            override fun isOneShot(): Boolean = true

            override fun writeTo(sink: BufferedSink) {
                MediaReader.openOriginalStream(context, uri).use { input ->
                    var toSkip = offset
                    val skipBuf = ByteArray(64 * 1024)
                    while (toSkip > 0) {
                        val skipped = input.skip(toSkip)
                        if (skipped > 0) {
                            toSkip -= skipped
                        } else {
                            val r = input.read(skipBuf, 0, minOf(skipBuf.size.toLong(), toSkip).toInt())
                            if (r <= 0) throw IOException("Unexpected EOF while seeking to offset $offset")
                            toSkip -= r
                        }
                    }

                    val buf = ByteArray(64 * 1024)
                    var remaining = length
                    while (remaining > 0) {
                        val read = input.read(buf, 0, minOf(buf.size.toLong(), remaining).toInt())
                        if (read <= 0) throw IOException("Unexpected EOF while reading chunk")
                        sink.write(buf, 0, read)
                        remaining -= read
                    }
                }
            }
        }

        val req = Request.Builder()
            .url("$base/api/v1/uploads/$uploadId")
            .header("Upload-Offset", offset.toString())
            .patch(body)
            .build()

        authedClient.newCall(req).execute().use { resp ->
            val serverOffset = resp.header("Upload-Offset")?.toLongOrNull()
            if (resp.isSuccessful) {
                return@withContext serverOffset ?: (offset + length)
            }
            val err = parseApiError(resp)
            if (resp.code == 409 && serverOffset != null) {
                return@withContext serverOffset
            }
            throw err
        }
    }

    suspend fun completeUpload(uploadId: String): MediaItemDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder()
            .url("$base/api/v1/uploads/$uploadId/complete")
            .post("{}".toRequestBody(jsonMediaType))
            .build()
        executeDecode(authedClient, req)
    }

    suspend fun checkHashes(hashes: List<String>): CheckHashesResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject {
            putJsonArray("hashes") { hashes.forEach { add(it) } }
        }.toString().toRequestBody(jsonMediaType)
        val req = Request.Builder().url("$base/api/v1/media/check-hashes").post(body).build()
        executeDecode(authedClient, req)
    }

    suspend fun trashBySha256(hashes: List<String>): Int = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject {
            putJsonArray("hashes") { hashes.forEach { add(it) } }
        }.toString().toRequestBody(jsonMediaType)
        val req = Request.Builder().url("$base/api/v1/media/trash/by-sha256").post(body).build()
        authedClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) throw parseApiError(resp)
            hashes.size
        }
    }

    // ---- Media, Albums, Trash ----

    suspend fun listMedia(
        cursor: String? = null,
        limit: Int = 60,
        trashed: Boolean = false,
        albumId: String? = null
    ): MediaListResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val url = StringBuilder("$base/api/v1/media?limit=$limit&trashed=$trashed")
        if (!cursor.isNullOrBlank()) url.append("&cursor=").append(Uri.encode(cursor))
        if (!albumId.isNullOrBlank()) url.append("&album_id=").append(Uri.encode(albumId))
        val req = Request.Builder().url(url.toString()).get().build()
        executeDecode(authedClient, req)
    }

    suspend fun trashMedia(id: String) = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder().url("$base/api/v1/media/$id/trash").post("{}".toRequestBody(jsonMediaType)).build()
        executeEmpty(authedClient, req)
    }

    suspend fun restoreMedia(id: String) = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder().url("$base/api/v1/media/$id/restore").post("{}".toRequestBody(jsonMediaType)).build()
        executeEmpty(authedClient, req)
    }

    suspend fun trashMediaBulk(ids: List<String>): Int = withContext(Dispatchers.IO) {
        val unique = ids.distinct()
        if (unique.isEmpty()) return@withContext 0
        val base = requireSessionBase()
        var count = 0
        unique.chunked(BULK_ID_BATCH_SIZE).forEach { chunk ->
            val body = buildJsonObject {
                putJsonArray("ids") { chunk.forEach { add(it) } }
            }.toString().toRequestBody(jsonMediaType)
            val req = Request.Builder()
                .url("$base/api/v1/media/trash/bulk")
                .post(body)
                .build()
            try {
                count += executeDecode<BulkTrashResponse>(authedClient, req).trashedCount
            } catch (e: ApiException) {
                if (e.statusCode != 404 && e.statusCode != 405) throw e
                // Older server without the bulk route: preserve behavior with per-item calls.
                chunk.forEach { trashMedia(it) }
                count += chunk.size
            }
        }
        count
    }

    suspend fun restoreMediaBulk(ids: List<String>): Int = withContext(Dispatchers.IO) {
        val unique = ids.distinct()
        if (unique.isEmpty()) return@withContext 0
        val base = requireSessionBase()
        var count = 0
        unique.chunked(BULK_ID_BATCH_SIZE).forEach { chunk ->
            val body = buildJsonObject {
                putJsonArray("ids") { chunk.forEach { add(it) } }
            }.toString().toRequestBody(jsonMediaType)
            val req = Request.Builder()
                .url("$base/api/v1/media/restore/bulk")
                .post(body)
                .build()
            try {
                count += executeDecode<BulkRestoreResponse>(authedClient, req).restoredCount
            } catch (e: ApiException) {
                if (e.statusCode != 404 && e.statusCode != 405) throw e
                chunk.forEach { restoreMedia(it) }
                count += chunk.size
            }
        }
        count
    }

    suspend fun deleteMediaPermanentlyBulk(ids: List<String>): Int = withContext(Dispatchers.IO) {
        val unique = ids.distinct()
        if (unique.isEmpty()) return@withContext 0
        val base = requireSessionBase()
        var count = 0
        unique.chunked(BULK_ID_BATCH_SIZE).forEach { chunk ->
            val body = buildJsonObject {
                putJsonArray("ids") { chunk.forEach { add(it) } }
            }.toString().toRequestBody(jsonMediaType)
            val req = Request.Builder()
                .url("$base/api/v1/media/delete/bulk")
                .post(body)
                .build()
            try {
                count += executeDecode<BulkDeleteResponse>(authedClient, req).deletedCount
            } catch (e: ApiException) {
                if (e.statusCode != 404 && e.statusCode != 405) throw e
                chunk.forEach { deleteMediaPermanently(it) }
                count += chunk.size
            }
        }
        count
    }

    suspend fun deleteMediaPermanently(id: String) = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder().url("$base/api/v1/media/$id").delete().build()
        executeEmpty(authedClient, req)
    }

    suspend fun emptyTrash() = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder().url("$base/api/v1/media/trash/empty").post("{}".toRequestBody(jsonMediaType)).build()
        executeEmpty(authedClient, req)
    }

    suspend fun listAlbums(): AlbumsResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val req = Request.Builder().url("$base/api/v1/albums").get().build()
        executeDecode(authedClient, req)
    }

    suspend fun createAlbum(name: String): AlbumDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject { put("name", name.trim()) }.toString().toRequestBody(jsonMediaType)
        val req = Request.Builder().url("$base/api/v1/albums").post(body).build()
        executeDecode(authedClient, req)
    }

    suspend fun deleteAlbum(id: String): AlbumDeleteResponse = deleteAlbums(listOf(id))

    suspend fun deleteAlbums(ids: List<String>): AlbumDeleteResponse = withContext(Dispatchers.IO) {
        val unique = ids.distinct()
        if (unique.isEmpty()) return@withContext AlbumDeleteResponse()
        val base = requireSessionBase()
        var deleted = 0
        var mediaTrashed = 0
        var syncedSuppressed = 0
        var skipped = 0
        unique.chunked(BULK_ID_BATCH_SIZE).forEach { chunk ->
            val body = buildJsonObject {
                putJsonArray("ids") { chunk.forEach { add(it) } }
            }.toString().toRequestBody(jsonMediaType)
            val req = Request.Builder()
                .url("$base/api/v1/albums/delete/bulk")
                .post(body)
                .build()
            val result = executeDecode<AlbumDeleteResponse>(authedClient, req)
            deleted += result.deletedCount
            mediaTrashed += result.mediaTrashedCount
            syncedSuppressed += result.syncedSuppressedCount
            skipped += result.skippedCount
        }
        AlbumDeleteResponse(
            deletedCount = deleted,
            mediaTrashedCount = mediaTrashed,
            syncedSuppressedCount = syncedSuppressed,
            skippedCount = skipped
        )
    }

    // ---- Admin Endpoints ----

    suspend fun adminOverview(): AdminOverviewDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/overview").get().build())
    }

    suspend fun adminListUsers(): AdminUsersResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/users").get().build())
    }

    suspend fun adminCreateUser(
        displayName: String,
        email: String,
        role: String,
        passwordLoginEnabled: Boolean,
        password: String,
        storageQuotaBytes: Long? = null
    ): AdminUserDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject {
            put("display_name", displayName.trim())
            put("email", email.trim())
            put("role", role)
            put("password_login_enabled", passwordLoginEnabled)
            if (password.isNotEmpty()) put("password", password)
            if (storageQuotaBytes != null) put("storage_quota_bytes", storageQuotaBytes)
        }.toString().toRequestBody(jsonMediaType)
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/users").post(body).build())
    }

    suspend fun adminUpdateUser(
        userId: String,
        displayName: String? = null,
        email: String? = null,
        role: String? = null,
        status: String? = null,
        passwordLoginEnabled: Boolean? = null,
        newPassword: String? = null,
        storageQuotaBytes: Long? = null,
        clearQuota: Boolean = false
    ): AdminUserDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject {
            if (displayName != null) put("display_name", displayName.trim())
            if (email != null) put("email", email.trim())
            if (role != null) put("role", role)
            if (status != null) put("status", status)
            if (passwordLoginEnabled != null) put("password_login_enabled", passwordLoginEnabled)
            if (!newPassword.isNullOrEmpty()) put("new_password", newPassword)
            if (storageQuotaBytes != null) put("storage_quota_bytes", storageQuotaBytes)
            if (clearQuota) put("clear_quota", true)
        }.toString().toRequestBody(jsonMediaType)
        executeDecode<AdminUserDto>(authedClient, Request.Builder().url("$base/api/v1/admin/users/$userId").patch(body).build())
    }

    suspend fun adminUpdateUserStatus(userId: String, status: String): AdminUserDto =
        adminUpdateUser(userId, status = status)

    suspend fun adminTogglePasswordLogin(userId: String, enabled: Boolean, newPassword: String? = null): AdminUserDto =
        adminUpdateUser(userId, passwordLoginEnabled = enabled, newPassword = newPassword)

    suspend fun adminDeleteUser(userId: String) = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeEmpty(authedClient, Request.Builder().url("$base/api/v1/admin/users/$userId").delete().build())
    }

    suspend fun adminCreateQr(userId: String, ttlSeconds: Int = 600): AdminQrResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject { put("ttl_seconds", ttlSeconds) }.toString().toRequestBody(jsonMediaType)
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/users/$userId/qr").post(body).build())
    }

    suspend fun adminRevokeQr(userId: String, tokenId: String) = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeEmpty(authedClient, Request.Builder().url("$base/api/v1/admin/users/$userId/qr/$tokenId").delete().build())
    }

    suspend fun adminListDevices(userId: String): AdminDevicesResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/users/$userId/devices").get().build())
    }

    suspend fun adminRevokeDevice(userId: String, deviceId: String) = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeEmpty(authedClient, Request.Builder().url("$base/api/v1/admin/users/$userId/devices/$deviceId/revoke").post("{}".toRequestBody(jsonMediaType)).build())
    }

    suspend fun adminAuditLogs(limit: Int = 100): AdminAuditLogsResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/audit-logs?limit=$limit").get().build())
    }

    suspend fun adminListMounts(): AdminMountsResponse = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/mounts").get().build())
    }

    suspend fun adminAddMount(label: String, path: String): AdminMountDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject {
            put("label", label.trim())
            put("path", path.trim())
        }.toString().toRequestBody(jsonMediaType)
        executeDecode(authedClient, Request.Builder().url("$base/api/v1/admin/mounts").post(body).build())
    }

    suspend fun adminUpdateMount(
        mountId: String,
        label: String? = null,
        enabled: Boolean? = null
    ): AdminMountDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        val body = buildJsonObject {
            if (label != null) put("label", label.trim())
            if (enabled != null) put("enabled", enabled)
        }.toString().toRequestBody(jsonMediaType)
        executeDecode(
            authedClient,
            Request.Builder().url("$base/api/v1/admin/mounts/$mountId").patch(body).build()
        )
    }

    suspend fun adminTransferMount(mountId: String): AdminMountJobDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(
            authedClient,
            Request.Builder()
                .url("$base/api/v1/admin/mounts/$mountId/transfer")
                .post("{}".toRequestBody(jsonMediaType))
                .build()
        )
    }

    suspend fun adminRemoveMount(mountId: String): AdminMountJobDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(
            authedClient,
            Request.Builder()
                .url("$base/api/v1/admin/mounts/$mountId/remove")
                .post("{}".toRequestBody(jsonMediaType))
                .build()
        )
    }

    suspend fun adminGetMountJob(jobId: String): AdminMountJobDto = withContext(Dispatchers.IO) {
        val base = requireSessionBase()
        executeDecode(
            authedClient,
            Request.Builder().url("$base/api/v1/admin/mounts/jobs/$jobId").get().build()
        )
    }

    private suspend fun refreshIfNeeded(failedAccessToken: String?): StoredSession? = refreshMutex.withLock {
        val current = store.currentSession() ?: return null
        if (failedAccessToken != null && current.accessToken != failedAccessToken) {
            // Another coroutine already rotated the token.
            return current
        }
        val body = buildJsonObject {
            put("refresh_token", current.refreshToken)
        }.toString().toRequestBody(jsonMediaType)
        val req = Request.Builder().url("${current.serverUrl}/api/v1/auth/refresh").post(body).build()
        return runCatching {
            val pair = executeDecode<TokenPairResponse>(baseClient, req)
            persistSession(current.serverUrl, pair, current.chunkSizeBytes)
        }.getOrElse {
            // Refresh rejected or revoked (e.g. replay/disabled user) -> clear local credentials.
            store.clearSession()
            null
        }
    }

    private fun persistSession(serverUrl: String, pair: TokenPairResponse, chunkSize: Long = 16L * 1024L * 1024L): StoredSession {
        val session = StoredSession(
            serverUrl = serverUrl,
            accessToken = pair.accessToken,
            accessExpiresAt = pair.accessExpiresAt,
            refreshToken = pair.refreshToken,
            refreshExpiresAt = pair.refreshExpiresAt,
            deviceId = pair.deviceId,
            userId = pair.user.id,
            displayName = pair.user.displayName,
            email = pair.user.email,
            role = pair.user.role,
            chunkSizeBytes = chunkSize
        )
        store.saveSession(session)
        return session
    }

    private fun requireSessionBase(): String =
        store.currentSession()?.serverUrl ?: throw ApiException(401, "unauthorized", "Not signed in")

    private inline fun <reified T> executeDecode(client: OkHttpClient, request: Request): T {
        client.newCall(request).execute().use { resp ->
            val raw = resp.body?.string().orEmpty()
            if (!resp.isSuccessful) {
                throw parseApiErrorBody(resp.code, raw)
            }
            return json.decodeFromString(raw)
        }
    }

    private fun executeEmpty(client: OkHttpClient, request: Request) {
        client.newCall(request).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw parseApiError(resp)
            }
        }
    }

    private fun parseApiError(resp: Response): ApiException {
        val raw = runCatching { resp.body?.string().orEmpty() }.getOrDefault("")
        return parseApiErrorBody(resp.code, raw)
    }

    private fun parseApiErrorBody(statusCode: Int, raw: String): ApiException {
        val env = runCatching { json.decodeFromString<ApiErrorEnvelope>(raw) }.getOrNull()
        val code = env?.error?.code.orEmpty().ifBlank { "http_$statusCode" }
        val msg = env?.error?.message.orEmpty().ifBlank { "Server error ($statusCode)" }
        return ApiException(statusCode, code, msg)
    }

    private fun responseCount(response: Response): Int {
        var r: Response? = response
        var count = 1
        while (r?.priorResponse != null) {
            count++
            r = r.priorResponse
        }
        return count
    }
}
