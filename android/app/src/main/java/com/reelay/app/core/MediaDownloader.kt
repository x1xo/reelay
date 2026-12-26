package com.reelay.app.core

import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Environment
import android.provider.MediaStore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.Request
import java.io.IOException
import java.security.MessageDigest

/**
 * Saves server originals into the device's media collections without altering the source bytes.
 * Images go to Pictures/Reelay and videos to Movies/Reelay. On Android 10+ an app may insert its
 * own media through MediaStore without any additional storage permission.
 */
class MediaDownloader(
    context: Context,
    private val apiClient: ApiClient
) {
    private val appContext = context.applicationContext

    suspend fun downloadOriginal(item: MediaItemDto) = withContext(Dispatchers.IO) {
        val isVideo = item.isVideo
        val collection = if (isVideo) {
            MediaStore.Video.Media.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)
        } else {
            MediaStore.Images.Media.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)
        }
        val relativePath =
            (if (isVideo) Environment.DIRECTORY_MOVIES else Environment.DIRECTORY_PICTURES) + "/Reelay/"
        val displayName = uniqueDisplayName(collection, relativePath, sanitizeFilename(item))
        val mimeType = item.mimeType.ifBlank { if (isVideo) "video/mp4" else "image/jpeg" }

        val values = ContentValues().apply {
            put(MediaStore.MediaColumns.DISPLAY_NAME, displayName)
            put(MediaStore.MediaColumns.MIME_TYPE, mimeType)
            put(MediaStore.MediaColumns.RELATIVE_PATH, relativePath)
            put(MediaStore.MediaColumns.IS_PENDING, 1)
        }

        val resolver = appContext.contentResolver
        val destination = resolver.insert(collection, values)
            ?: throw IOException("Could not create a local file")
        try {
            val request = Request.Builder().url(apiClient.mediaOriginalUrl(item.id)).build()
            apiClient.authedClient.newCall(request).execute().use { response ->
                if (!response.isSuccessful) {
                    throw IOException("Server returned HTTP ${response.code}")
                }
                val body = response.body ?: throw IOException("Server returned an empty response")
                val digest = MessageDigest.getInstance("SHA-256")
                var totalBytes = 0L
                val output = resolver.openOutputStream(destination, "w")
                    ?: throw IOException("Could not open the local file for writing")
                output.use { out ->
                    body.byteStream().use { input ->
                        val buffer = ByteArray(64 * 1024)
                        while (true) {
                            val count = input.read(buffer)
                            if (count <= 0) break
                            out.write(buffer, 0, count)
                            digest.update(buffer, 0, count)
                            totalBytes += count
                        }
                    }
                }
                val actualSha = digest.digest().joinToString("") { "%02x".format(it) }
                if (totalBytes != item.sizeBytes) {
                    throw IOException("Downloaded size $totalBytes does not match expected ${item.sizeBytes}")
                }
                if (!actualSha.equals(item.sha256, ignoreCase = true)) {
                    throw IOException("Downloaded SHA-256 does not match the server original")
                }
            }

            val completed = ContentValues().apply {
                put(MediaStore.MediaColumns.IS_PENDING, 0)
            }
            resolver.update(destination, completed, null, null)
        } catch (t: Throwable) {
            runCatching { resolver.delete(destination, null, null) }
            throw t
        }
    }

    private fun sanitizeFilename(item: MediaItemDto): String {
        val raw = item.originalFilename.substringAfterLast('/').substringAfterLast('\\')
        val cleaned = raw.map { ch ->
            if (ch.isISOControl() || ch in "\\/:*?\"<>|") '_' else ch
        }.joinToString("").trim().trim('.')
        if (cleaned.isNotBlank()) return cleaned.take(180)

        val extension = when (item.mimeType.lowercase()) {
            "image/jpeg" -> ".jpg"
            "image/png" -> ".png"
            "image/webp" -> ".webp"
            "image/gif" -> ".gif"
            "image/heic", "image/heif" -> ".heic"
            "video/mp4" -> ".mp4"
            "video/quicktime" -> ".mov"
            "video/webm" -> ".webm"
            else -> ""
        }
        return item.id + extension
    }

    /**
     * Never replaces an existing file. A numeric suffix is added when the display name is already
     * used in the destination folder.
     */
    private fun uniqueDisplayName(collection: Uri, relativePath: String, wanted: String): String {
        val existing = runCatching {
            appContext.contentResolver.query(
                collection,
                arrayOf(MediaStore.MediaColumns.DISPLAY_NAME),
                "${MediaStore.MediaColumns.RELATIVE_PATH} = ?",
                arrayOf(relativePath),
                null
            )?.use { cursor ->
                buildSet {
                    while (cursor.moveToNext()) {
                        cursor.getString(0)?.let { add(it) }
                    }
                }
            } ?: emptySet()
        }.getOrDefault(emptySet())

        if (wanted !in existing) return wanted

        val dot = wanted.lastIndexOf('.')
        val base = if (dot > 0) wanted.substring(0, dot) else wanted
        val extension = if (dot > 0) wanted.substring(dot) else ""
        var suffix = 1
        while (true) {
            val candidate = "$base ($suffix)$extension"
            if (candidate !in existing) return candidate
            suffix++
        }
    }
}
