package com.reelay.app.core

import android.Manifest
import android.content.ContentUris
import android.content.Context
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.MediaStore
import androidx.core.content.ContextCompat
import java.io.InputStream
import java.security.MessageDigest

data class LocalMediaEntry(
    val mediaStoreKey: String,   // "<collection>:<id>" unique across Images/Video/Downloads
    val contentUri: Uri,
    val displayName: String,
    val mimeType: String,
    val sizeBytes: Long,
    val relativePath: String,
    val bucketDisplayName: String,
    val dateTakenMs: Long?,
    val dateAddedSec: Long?,
    val dateModifiedSec: Long,
    val width: Int?,
    val height: Int?,
    val orientation: Int?,
    val durationMs: Long?
) {
    val folderLabel: String
        get() = bucketDisplayName.ifBlank {
            relativePath.trim('/').substringAfterLast('/').ifBlank { "Device" }
        }
}

object MediaReader {

    fun requiredMediaPermissions(): Array<String> = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
        arrayOf(
            Manifest.permission.READ_MEDIA_IMAGES,
            Manifest.permission.READ_MEDIA_VIDEO,
            Manifest.permission.ACCESS_MEDIA_LOCATION
        )
    } else {
        arrayOf(
            Manifest.permission.READ_EXTERNAL_STORAGE,
            Manifest.permission.ACCESS_MEDIA_LOCATION
        )
    }

    fun hasMediaReadPermission(context: Context): Boolean {
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            ContextCompat.checkSelfPermission(context, Manifest.permission.READ_MEDIA_IMAGES) == PackageManager.PERMISSION_GRANTED &&
                ContextCompat.checkSelfPermission(context, Manifest.permission.READ_MEDIA_VIDEO) == PackageManager.PERMISSION_GRANTED
        } else {
            ContextCompat.checkSelfPermission(context, Manifest.permission.READ_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED
        }
    }

    fun hasMediaLocationPermission(context: Context): Boolean =
        ContextCompat.checkSelfPermission(context, Manifest.permission.ACCESS_MEDIA_LOCATION) == PackageManager.PERMISSION_GRANTED

    /**
     * CRITICAL: Always wrap content URIs with MediaStore.setRequireOriginal(uri) on Android 10+
     * before opening the stream so Android does NOT redact GPS coordinates or EXIF/XMP/QuickTime metadata.
     */
    fun openOriginalStream(context: Context, uri: Uri): InputStream {
        val targetUri = try {
            if (hasMediaLocationPermission(context)) {
                MediaStore.setRequireOriginal(uri)
            } else {
                uri
            }
        } catch (_: UnsupportedOperationException) {
            uri
        }
        return context.contentResolver.openInputStream(targetUri)
            ?: throw IllegalStateException("Unable to open input stream for media item")
    }

    /**
     * Streams exact untouched raw bytes through SHA-256 without ever decoding or touching metadata.
     */
    fun computeSha256(context: Context, uri: Uri): Pair<String, Long> {
        val digest = MessageDigest.getInstance("SHA-256")
        val buffer = ByteArray(64 * 1024)
        var total = 0L
        openOriginalStream(context, uri).use { stream ->
            while (true) {
                val read = stream.read(buffer)
                if (read <= 0) break
                digest.update(buffer, 0, read)
                total += read
            }
        }
        val hex = digest.digest().joinToString("") { "%02x".format(it) }
        return hex to total
    }

    fun queryAllMedia(context: Context): List<LocalMediaEntry> {
        if (!hasMediaReadPermission(context)) return emptyList()
        val results = mutableListOf<LocalMediaEntry>()
        results.addAll(queryCollection(context, "img", MediaStore.Images.Media.EXTERNAL_CONTENT_URI, downloadsOnlyMedia = false))
        results.addAll(queryCollection(context, "vid", MediaStore.Video.Media.EXTERNAL_CONTENT_URI, downloadsOnlyMedia = false))
        results.addAll(queryCollection(context, "dl", MediaStore.Downloads.EXTERNAL_CONTENT_URI, downloadsOnlyMedia = true))
        // Deduplicate entries that appear in both Downloads and Images/Video by (displayName, sizeBytes, dateModifiedSec).
        val seen = HashSet<String>(results.size)
        return results.filter { entry ->
            val key = "${entry.relativePath}|${entry.displayName}|${entry.sizeBytes}|${entry.dateModifiedSec}"
            seen.add(key)
        }
    }

    fun listFolders(context: Context): List<String> {
        return queryAllMedia(context)
            .map { it.folderLabel }
            .distinct()
            .sortedBy { it.lowercase() }
    }

    private fun queryCollection(
        context: Context,
        prefix: String,
        collectionUri: Uri,
        downloadsOnlyMedia: Boolean
    ): List<LocalMediaEntry> {
        val list = mutableListOf<LocalMediaEntry>()
        val projection = mutableListOf(
            MediaStore.MediaColumns._ID,
            MediaStore.MediaColumns.DISPLAY_NAME,
            MediaStore.MediaColumns.MIME_TYPE,
            MediaStore.MediaColumns.SIZE,
            MediaStore.MediaColumns.RELATIVE_PATH,
            MediaStore.MediaColumns.BUCKET_DISPLAY_NAME,
            MediaStore.MediaColumns.DATE_TAKEN,
            MediaStore.MediaColumns.DATE_ADDED,
            MediaStore.MediaColumns.DATE_MODIFIED,
            MediaStore.MediaColumns.WIDTH,
            MediaStore.MediaColumns.HEIGHT,
            MediaStore.MediaColumns.IS_PENDING
        )
        if (prefix != "dl") {
            projection.add(MediaStore.MediaColumns.ORIENTATION)
        }
        if (prefix == "vid" || prefix == "dl") {
            projection.add(MediaStore.MediaColumns.DURATION)
        }

        // Always filter IS_PENDING = 0 so half-written camera captures/downloads are skipped.
        // Filter Downloads strictly to image/* and video/*.
        val selection = if (downloadsOnlyMedia) {
            "${MediaStore.MediaColumns.IS_PENDING} = 0 AND (${MediaStore.MediaColumns.MIME_TYPE} LIKE 'image/%' OR ${MediaStore.MediaColumns.MIME_TYPE} LIKE 'video/%')"
        } else {
            "${MediaStore.MediaColumns.IS_PENDING} = 0"
        }

        val sortOrder = "${MediaStore.MediaColumns.DATE_MODIFIED} DESC"
        runCatching {
            context.contentResolver.query(
                collectionUri,
                projection.toTypedArray(),
                selection,
                null,
                sortOrder
            )?.use { cursor ->
                val idIdx = cursor.getColumnIndexOrThrow(MediaStore.MediaColumns._ID)
                val nameIdx = cursor.getColumnIndex(MediaStore.MediaColumns.DISPLAY_NAME)
                val mimeIdx = cursor.getColumnIndex(MediaStore.MediaColumns.MIME_TYPE)
                val sizeIdx = cursor.getColumnIndex(MediaStore.MediaColumns.SIZE)
                val relIdx = cursor.getColumnIndex(MediaStore.MediaColumns.RELATIVE_PATH)
                val bucketIdx = cursor.getColumnIndex(MediaStore.MediaColumns.BUCKET_DISPLAY_NAME)
                val takenIdx = cursor.getColumnIndex(MediaStore.MediaColumns.DATE_TAKEN)
                val addedIdx = cursor.getColumnIndex(MediaStore.MediaColumns.DATE_ADDED)
                val modIdx = cursor.getColumnIndex(MediaStore.MediaColumns.DATE_MODIFIED)
                val wIdx = cursor.getColumnIndex(MediaStore.MediaColumns.WIDTH)
                val hIdx = cursor.getColumnIndex(MediaStore.MediaColumns.HEIGHT)
                val orientIdx = cursor.getColumnIndex(MediaStore.MediaColumns.ORIENTATION)
                val durIdx = cursor.getColumnIndex(MediaStore.MediaColumns.DURATION)

                while (cursor.moveToNext()) {
                    val id = cursor.getLong(idIdx)
                    val mime = if (mimeIdx >= 0 && !cursor.isNull(mimeIdx)) cursor.getString(mimeIdx) else ""
                    if (!mime.startsWith("image/", true) && !mime.startsWith("video/", true)) continue
                    val size = if (sizeIdx >= 0 && !cursor.isNull(sizeIdx)) cursor.getLong(sizeIdx) else 0L
                    if (size <= 0L) continue

                    val uri = ContentUris.withAppendedId(collectionUri, id)
                    list.add(
                        LocalMediaEntry(
                            mediaStoreKey = "$prefix:$id",
                            contentUri = uri,
                            displayName = if (nameIdx >= 0 && !cursor.isNull(nameIdx)) cursor.getString(nameIdx) else "media_$id",
                            mimeType = mime,
                            sizeBytes = size,
                            relativePath = if (relIdx >= 0 && !cursor.isNull(relIdx)) cursor.getString(relIdx) else "",
                            bucketDisplayName = if (bucketIdx >= 0 && !cursor.isNull(bucketIdx)) cursor.getString(bucketIdx) else "",
                            dateTakenMs = if (takenIdx >= 0 && !cursor.isNull(takenIdx)) cursor.getLong(takenIdx).takeIf { it > 0 } else null,
                            dateAddedSec = if (addedIdx >= 0 && !cursor.isNull(addedIdx)) cursor.getLong(addedIdx).takeIf { it > 0 } else null,
                            dateModifiedSec = if (modIdx >= 0 && !cursor.isNull(modIdx)) cursor.getLong(modIdx) else 0L,
                            width = if (wIdx >= 0 && !cursor.isNull(wIdx)) cursor.getInt(wIdx).takeIf { it > 0 } else null,
                            height = if (hIdx >= 0 && !cursor.isNull(hIdx)) cursor.getInt(hIdx).takeIf { it > 0 } else null,
                            orientation = if (orientIdx >= 0 && !cursor.isNull(orientIdx)) cursor.getInt(orientIdx) else null,
                            durationMs = if (durIdx >= 0 && !cursor.isNull(durIdx)) cursor.getLong(durIdx).takeIf { it > 0 } else null
                        )
                    )
                }
            }
        }
        return list
    }
}
