package com.reelay.app.core

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject

@Serializable
data class ApiErrorEnvelope(val error: ApiErrorBody? = null)

@Serializable
data class ApiErrorBody(val code: String = "", val message: String = "")

@Serializable
data class QrPayload(
    val v: Int = 1,
    val server: String,
    val token: String
)

@Serializable
data class UserSummary(
    val id: String,
    val email: String = "",
    @SerialName("display_name") val displayName: String,
    val role: String,
    val status: String,
    @SerialName("password_login_enabled") val passwordLoginEnabled: Boolean = false,
    @SerialName("storage_quota_bytes") val storageQuotaBytes: Long? = null
)

@Serializable
data class TokenPairResponse(
    @SerialName("access_token") val accessToken: String,
    @SerialName("access_expires_at") val accessExpiresAt: String,
    @SerialName("refresh_token") val refreshToken: String,
    @SerialName("refresh_expires_at") val refreshExpiresAt: String,
    val user: UserSummary,
    @SerialName("device_id") val deviceId: String
)

@Serializable
data class MeResponse(
    val user: UserSummary,
    @SerialName("device_id") val deviceId: String,
    @SerialName("device_name") val deviceName: String = "",
    @SerialName("storage_used") val storageUsed: Long = 0,
    @SerialName("media_count") val mediaCount: Long = 0,
    @SerialName("chunk_size") val chunkSize: Long = 16L * 1024L * 1024L,
    @SerialName("max_chunk_size") val maxChunkSize: Long = 25L * 1024L * 1024L
)

@Serializable
data class MediaItemDto(
    val id: String,
    @SerialName("original_filename") val originalFilename: String,
    @SerialName("mime_type") val mimeType: String,
    @SerialName("size_bytes") val sizeBytes: Long,
    val sha256: String,
    @SerialName("has_thumbnail") val hasThumbnail: Boolean = false,
    @SerialName("taken_at") val takenAt: String? = null,
    @SerialName("created_at") val createdAt: String,
    @SerialName("client_modified_at") val clientModifiedAt: String? = null,
    @SerialName("source_metadata") val sourceMetadata: JsonObject? = null,
    @SerialName("trashed_at") val trashedAt: String? = null,
    @SerialName("sort_time") val sortTime: String = ""
) {
    val isVideo: Boolean get() = mimeType.startsWith("video/", ignoreCase = true)
}

@Serializable
data class MediaListResponse(
    val items: List<MediaItemDto> = emptyList(),
    @SerialName("next_cursor") val nextCursor: String? = null
)

@Serializable
data class BulkTrashResponse(
    @SerialName("trashed_count") val trashedCount: Int = 0,
    @SerialName("requested_count") val requestedCount: Int = 0
)

@Serializable
data class BulkRestoreResponse(
    @SerialName("restored_count") val restoredCount: Int = 0,
    @SerialName("requested_count") val requestedCount: Int = 0
)

@Serializable
data class BulkDeleteResponse(
    @SerialName("deleted_count") val deletedCount: Int = 0,
    @SerialName("skipped_count") val skippedCount: Int = 0,
    @SerialName("requested_count") val requestedCount: Int = 0
)

@Serializable
data class AlbumDto(
    val id: String,
    val name: String,
    val kind: String,
    @SerialName("item_count") val itemCount: Long = 0,
    @SerialName("cover_media_id") val coverMediaId: String? = null,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = ""
)

@Serializable
data class AlbumsResponse(val albums: List<AlbumDto> = emptyList())

@Serializable
data class AlbumDeleteResponse(
    @SerialName("deleted_count") val deletedCount: Int = 0,
    @SerialName("media_trashed_count") val mediaTrashedCount: Int = 0,
    @SerialName("synced_suppressed_count") val syncedSuppressedCount: Int = 0,
    @SerialName("skipped_count") val skippedCount: Int = 0
)

@Serializable
data class UploadMetadataPayload(
    @SerialName("relative_path") val relativePath: String? = null,
    @SerialName("bucket_display_name") val bucketDisplayName: String? = null,
    @SerialName("date_taken_ms") val dateTakenMs: Long? = null,
    @SerialName("date_added_s") val dateAddedSec: Long? = null,
    @SerialName("date_modified_s") val dateModifiedSec: Long? = null,
    val width: Int? = null,
    val height: Int? = null,
    val orientation: Int? = null,
    @SerialName("duration_ms") val durationMs: Long? = null
)

@Serializable
data class CreateUploadRequest(
    @SerialName("expected_size") val expectedSize: Long,
    @SerialName("expected_sha256") val expectedSha256: String,
    @SerialName("chunk_size") val chunkSize: Long,
    @SerialName("original_filename") val originalFilename: String,
    @SerialName("mime_type") val mimeType: String,
    val metadata: UploadMetadataPayload
)

@Serializable
data class CreateUploadResponse(
    val status: String,
    @SerialName("upload_id") val uploadId: String? = null,
    @SerialName("chunk_size") val chunkSize: Long = 16L * 1024L * 1024L,
    @SerialName("received_offset") val receivedOffset: Long = 0,
    @SerialName("expires_at") val expiresAt: String? = null,
    val media: MediaItemDto? = null
)

@Serializable
data class UploadProgressResponse(
    @SerialName("upload_id") val uploadId: String,
    @SerialName("expected_size") val expectedSize: Long,
    @SerialName("received_offset") val receivedOffset: Long,
    @SerialName("chunk_size") val chunkSize: Long
)

@Serializable
data class CheckHashesResponse(
    val existing: Map<String, ExistingHashEntry> = emptyMap()
)

@Serializable
data class ExistingHashEntry(
    @SerialName("media_id") val mediaId: String,
    val trashed: Boolean = false
)

// Admin DTOs
@Serializable
data class DiskStatsDto(
    @SerialName("total_bytes") val totalBytes: Long = 0,
    @SerialName("free_bytes") val freeBytes: Long = 0,
    @SerialName("avail_bytes") val availBytes: Long = 0
)

@Serializable
data class AdminOverviewDto(
    @SerialName("users_total") val usersTotal: Long = 0,
    @SerialName("users_active") val usersActive: Long = 0,
    @SerialName("media_total") val mediaTotal: Long = 0,
    @SerialName("media_trashed") val mediaTrashed: Long = 0,
    @SerialName("storage_used") val storageUsed: Long = 0,
    @SerialName("active_uploads") val activeUploads: Long = 0,
    @SerialName("active_devices") val activeDevices: Long = 0,
    @SerialName("storage_mounts") val storageMounts: Int = 0,
    @SerialName("storage_mounts_online") val storageMountsOnline: Int = 0,
    val disk: DiskStatsDto = DiskStatsDto()
)

@Serializable
data class AdminUserDto(
    val id: String,
    val email: String = "",
    @SerialName("display_name") val displayName: String,
    val role: String,
    val status: String,
    @SerialName("password_login_enabled") val passwordLoginEnabled: Boolean = false,
    @SerialName("storage_quota_bytes") val storageQuotaBytes: Long? = null,
    @SerialName("storage_used_bytes") val storageUsedBytes: Long = 0,
    @SerialName("media_count") val mediaCount: Long = 0,
    @SerialName("active_device_count") val activeDeviceCount: Long = 0,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = ""
)

@Serializable
data class AdminUsersResponse(val users: List<AdminUserDto> = emptyList())

@Serializable
data class AdminQrResponse(
    @SerialName("token_id") val tokenId: String,
    @SerialName("user_id") val userId: String,
    @SerialName("server_url") val serverUrl: String,
    @SerialName("expires_at") val expiresAt: String,
    val payload: String,
    @SerialName("qr_png_base64") val qrPngBase64: String
)

@Serializable
data class AdminDeviceDto(
    val id: String,
    @SerialName("device_name") val deviceName: String,
    @SerialName("app_version") val appVersion: String = "",
    @SerialName("last_seen_at") val lastSeenAt: String,
    @SerialName("revoked_at") val revokedAt: String? = null,
    @SerialName("created_at") val createdAt: String
)

@Serializable
data class AdminDevicesResponse(val devices: List<AdminDeviceDto> = emptyList())

@Serializable
data class AdminAuditLogDto(
    val id: Long,
    @SerialName("actor_name") val actorName: String = "",
    val action: String,
    @SerialName("target_type") val targetType: String,
    @SerialName("target_id") val targetId: String = "",
    @SerialName("ip_address") val ipAddress: String = "",
    @SerialName("created_at") val createdAt: String
)

@Serializable
data class AdminAuditLogsResponse(val logs: List<AdminAuditLogDto> = emptyList())

@Serializable
data class AdminMountDto(
    val id: String,
    val label: String = "",
    val path: String = "",
    val enabled: Boolean = true,
    val online: Boolean = false,
    val busy: Boolean = false,
    @SerialName("total_bytes") val totalBytes: Long = 0,
    @SerialName("free_bytes") val freeBytes: Long = 0,
    @SerialName("avail_bytes") val availBytes: Long = 0,
    @SerialName("used_bytes") val usedBytes: Long = 0,
    @SerialName("media_count") val mediaCount: Long = 0,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = ""
)

@Serializable
data class AdminMountJobDto(
    val id: String,
    @SerialName("mount_id") val mountId: String = "",
    @SerialName("mount_label") val mountLabel: String = "",
    val kind: String = "",
    val state: String = "",
    @SerialName("total_files") val totalFiles: Long = 0,
    @SerialName("completed_files") val completedFiles: Long = 0,
    @SerialName("total_bytes") val totalBytes: Long = 0,
    @SerialName("completed_bytes") val completedBytes: Long = 0,
    val error: String = "",
    @SerialName("started_at") val startedAt: String = "",
    @SerialName("finished_at") val finishedAt: String = ""
)

@Serializable
data class AdminMountsResponse(
    val mounts: List<AdminMountDto> = emptyList(),
    @SerialName("active_job") val activeJob: AdminMountJobDto? = null
)
