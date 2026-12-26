package com.reelay.app.ui.gallery

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.DeleteOutline
import androidx.compose.material.icons.rounded.Download
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.reelay.app.core.ApiClient
import com.reelay.app.core.MediaDownloader
import com.reelay.app.core.MediaItemDto
import com.reelay.app.ui.components.EmptyPlaceholder
import com.reelay.app.ui.components.MediaGridTile
import com.reelay.app.ui.components.MediaLightboxDialog
import com.reelay.app.ui.components.MediaSelectionToolbar
import com.reelay.app.ui.components.formatDayHeader
import com.reelay.app.ui.components.rememberDragSelectionModifier
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

private sealed interface GalleryOperation {
    data class Downloading(
        val completed: Int,
        val total: Int,
        val currentName: String
    ) : GalleryOperation

    data class Bulk(val label: String) : GalleryOperation
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GalleryScreen(
    apiClient: ApiClient,
    albumId: String? = null,
    refreshKey: Int = 0
) {
    val scope = rememberCoroutineScope()
    val gridState = rememberLazyGridState()
    val context = LocalContext.current
    val snackbarHostState = remember { SnackbarHostState() }
    val downloader = remember(apiClient) { MediaDownloader(context.applicationContext, apiClient) }

    var items by remember(albumId) { mutableStateOf<List<MediaItemDto>>(emptyList()) }
    var nextCursor by remember(albumId) { mutableStateOf<String?>(null) }
    var loading by remember(albumId) { mutableStateOf(true) }
    var loadingMore by remember(albumId) { mutableStateOf(false) }
    var refreshing by remember(albumId) { mutableStateOf(false) }
    var errorMsg by remember(albumId) { mutableStateOf<String?>(null) }
    var selectedItem by remember { mutableStateOf<MediaItemDto?>(null) }
    var confirmTrashItem by remember { mutableStateOf<MediaItemDto?>(null) }
    var selectedIds by remember(albumId) { mutableStateOf<Set<String>>(emptySet()) }
    var operation by remember { mutableStateOf<GalleryOperation?>(null) }
    var confirmTrashSelection by remember { mutableStateOf(false) }

    val selectedItems = remember(items, selectedIds) { items.filter { it.id in selectedIds } }
    val selectionActive = selectedItems.isNotEmpty()
    val busy = operation != null

    fun showMessage(message: String, long: Boolean = false) {
        scope.launch {
            snackbarHostState.currentSnackbarData?.dismiss()
            snackbarHostState.showSnackbar(
                message = message,
                duration = if (long) SnackbarDuration.Long else SnackbarDuration.Short
            )
        }
    }

    fun loadInitial(isRefresh: Boolean = false) {
        scope.launch {
            if (isRefresh) refreshing = true else loading = true
            errorMsg = null
            runCatching {
                apiClient.listMedia(cursor = null, limit = 60, trashed = false, albumId = albumId)
            }.onSuccess { resp ->
                items = resp.items
                nextCursor = resp.nextCursor
            }.onFailure { err ->
                errorMsg = err.message ?: "Failed to load gallery"
            }
            loading = false
            refreshing = false
        }
    }

    fun loadMore() {
        val cursor = nextCursor ?: return
        if (loadingMore || loading) return
        scope.launch {
            loadingMore = true
            runCatching {
                apiClient.listMedia(cursor = cursor, limit = 60, trashed = false, albumId = albumId)
            }.onSuccess { resp ->
                items = (items + resp.items).distinctBy { it.id }
                nextCursor = resp.nextCursor
            }
            loadingMore = false
        }
    }

    fun downloadSelected() {
        val targets = selectedItems
        if (targets.isEmpty() || operation != null) return
        scope.launch {
            val failedIds = LinkedHashSet<String>()
            var downloaded = 0
            var firstError: String? = null
            operation = GalleryOperation.Downloading(0, targets.size, targets.first().originalFilename)
            try {
                targets.forEachIndexed { index, item ->
                    operation = GalleryOperation.Downloading(index, targets.size, item.originalFilename)
                    try {
                        downloader.downloadOriginal(item)
                        downloaded++
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        failedIds += item.id
                        if (firstError == null) {
                            firstError = "${item.originalFilename}: ${e.message ?: "download failed"}"
                        }
                    }
                    operation = GalleryOperation.Downloading(index + 1, targets.size, item.originalFilename)
                }
            } finally {
                operation = null
            }
            selectedIds = failedIds
            val hasImages = targets.any { !it.isVideo }
            val hasVideos = targets.any { it.isVideo }
            val location = when {
                hasImages && hasVideos -> "Pictures/Reelay and Movies/Reelay"
                hasImages -> "Pictures/Reelay"
                else -> "Movies/Reelay"
            }
            val message = when {
                failedIds.isEmpty() ->
                    "Downloaded $downloaded item${if (downloaded == 1) "" else "s"} to $location"
                downloaded == 0 ->
                    "Could not download ${failedIds.size} item${if (failedIds.size == 1) "" else "s"}" +
                        (firstError?.take(120)?.let { ": $it" } ?: "")
                else ->
                    "Downloaded $downloaded item${if (downloaded == 1) "" else "s"} to $location, " +
                        "${failedIds.size} failed" +
                        (firstError?.take(120)?.let { ": $it" } ?: "")
            }
            showMessage(message, long = failedIds.isNotEmpty())
        }
    }

    fun trashSelected() {
        val targets = selectedItems
        if (targets.isEmpty() || operation != null) return
        scope.launch {
            val label = "Moving ${targets.size} item${if (targets.size == 1) "" else "s"} to Trash…"
            operation = GalleryOperation.Bulk(label)
            try {
                apiClient.trashMediaBulk(targets.map { it.id })
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showMessage(
                    "Could not move ${targets.size} item${if (targets.size == 1) "" else "s"} to Trash" +
                        (e.message?.take(120)?.let { ": $it" } ?: ""),
                    long = true
                )
                return@launch
            } finally {
                operation = null
            }
            val ids = targets.mapTo(HashSet()) { it.id }
            items = items.filterNot { it.id in ids }
            selectedIds = emptySet()
            showMessage("Moved ${targets.size} item${if (targets.size == 1) "" else "s"} to Trash")
        }
    }

    LaunchedEffect(albumId, refreshKey) { loadInitial() }

    LaunchedEffect(items) {
        if (selectedIds.isNotEmpty()) {
            val present = items.mapTo(HashSet()) { it.id }
            val remaining = selectedIds.intersect(present)
            if (remaining.size != selectedIds.size) selectedIds = remaining
        }
    }

    BackHandler(enabled = selectionActive) {
        if (operation == null) selectedIds = emptySet()
    }

    val shouldLoadMore by remember {
        derivedStateOf {
            val lastVisible = gridState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0
            val total = gridState.layoutInfo.totalItemsCount
            total > 0 && lastVisible >= total - 12 && nextCursor != null
        }
    }
    LaunchedEffect(shouldLoadMore) {
        if (shouldLoadMore) loadMore()
    }

    val grouped = remember(items) {
        items.groupBy { formatDayHeader(it.takenAt ?: it.clientModifiedAt ?: it.createdAt) }
    }
    val gridRows = remember(grouped) {
        grouped.values.flatMap { dayItems -> dayItems.chunked(3) }
    }
    val rowSets = remember(gridRows) {
        gridRows.map { row -> row.mapTo(HashSet()) { it.id } }
    }
    val rowForId = remember(rowSets) {
        buildMap<String, Int> {
            rowSets.forEachIndexed { index, row -> row.forEach { put(it, index) } }
        }
    }
    val dragSelectionModifier = rememberDragSelectionModifier(
        gridState = gridState,
        rowForId = rowForId,
        rows = rowSets,
        enabled = operation == null,
        onSelect = { ids ->
            if (operation == null) {
                val next = selectedIds + ids
                if (next.size != selectedIds.size) selectedIds = next
            }
        }
    )

    Box(modifier = Modifier.fillMaxSize()) {
        Column(modifier = Modifier.fillMaxSize()) {
            if (selectionActive) {
                MediaSelectionToolbar(
                    selectedCount = selectedItems.size,
                    busy = busy,
                    onClose = { selectedIds = emptySet() },
                    progressText = when (val op = operation) {
                        is GalleryOperation.Downloading ->
                            if (op.completed >= op.total) "Finishing download…"
                            else "Downloading ${op.completed + 1} of ${op.total}: ${op.currentName}"
                        is GalleryOperation.Bulk -> op.label
                        null -> null
                    },
                    progressFraction = (operation as? GalleryOperation.Downloading)?.let { op ->
                        op.completed.toFloat() / op.total.coerceAtLeast(1).toFloat()
                    }
                ) {
                    IconButton(
                        onClick = { downloadSelected() },
                        enabled = !busy && selectedItems.isNotEmpty()
                    ) {
                        Icon(Icons.Rounded.Download, contentDescription = "Download selected")
                    }
                    IconButton(
                        onClick = { confirmTrashSelection = true },
                        enabled = !busy && selectedItems.isNotEmpty()
                    ) {
                        Icon(
                            Icons.Rounded.DeleteOutline,
                            contentDescription = "Move selected to Trash"
                        )
                    }
                }
            }

            PullToRefreshBox(
                isRefreshing = refreshing,
                onRefresh = { if (operation == null) loadInitial(isRefresh = true) },
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
            ) {
                when {
                    loading && items.isEmpty() -> {
                        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                            CircularProgressIndicator(strokeWidth = 2.dp)
                        }
                    }
                    errorMsg != null && items.isEmpty() -> {
                        EmptyPlaceholder(title = "Unable to load", subtitle = errorMsg!!)
                    }
                    items.isEmpty() -> {
                        EmptyPlaceholder(
                            title = "No photos or videos yet",
                            subtitle = if (albumId == null) "Backed-up items will appear here automatically." else "This album has no items yet."
                        )
                    }
                    else -> {
                        LazyVerticalGrid(
                            columns = GridCells.Fixed(3),
                            state = gridState,
                            contentPadding = PaddingValues(horizontal = 4.dp, vertical = 8.dp),
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            verticalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .fillMaxSize()
                                .then(dragSelectionModifier)
                        ) {
                            grouped.forEach { (dayLabel, dayItems) ->
                                item(span = { GridItemSpan(maxLineSpan) }, key = "hdr_$dayLabel") {
                                    Text(
                                        text = dayLabel,
                                        style = MaterialTheme.typography.labelMedium,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .padding(horizontal = 10.dp, vertical = 10.dp)
                                    )
                                }
                                items(dayItems, key = { it.id }) { media ->
                                    MediaGridTile(
                                        item = media,
                                        thumbnailUrl = apiClient.mediaThumbnailUrl(media.id),
                                        selected = media.id in selectedIds,
                                        selectionMode = selectionActive,
                                        onClick = {
                                            if (operation == null) {
                                                if (selectionActive) {
                                                    selectedIds = if (media.id in selectedIds) {
                                                        selectedIds - media.id
                                                    } else {
                                                        selectedIds + media.id
                                                    }
                                                } else {
                                                    selectedItem = media
                                                }
                                            }
                                        },
                                        onLongClick = {
                                            if (operation == null) selectedIds = selectedIds + media.id
                                        }
                                    )
                                }
                            }
                            if (loadingMore) {
                                item(span = { GridItemSpan(maxLineSpan) }) {
                                    Box(
                                        modifier = Modifier.fillMaxWidth().padding(16.dp),
                                        contentAlignment = Alignment.Center
                                    ) {
                                        CircularProgressIndicator(strokeWidth = 2.dp)
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }

        SnackbarHost(
            hostState = snackbarHostState,
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .padding(8.dp)
        )
    }

    selectedItem?.let { item ->
        MediaLightboxDialog(
            item = item,
            apiClient = apiClient,
            isTrashed = false,
            onDismiss = { selectedItem = null },
            onTrash = { confirmTrashItem = item }
        )
    }

    confirmTrashItem?.let { item ->
        AlertDialog(
            onDismissRequest = { confirmTrashItem = null },
            title = { Text("Move to Trash?") },
            text = { Text("\"${item.originalFilename}\" will be moved to Trash and can be restored later.") },
            confirmButton = {
                TextButton(onClick = {
                    val target = item
                    confirmTrashItem = null
                    selectedItem = null
                    scope.launch {
                        runCatching { apiClient.trashMedia(target.id) }.onSuccess {
                            items = items.filterNot { it.id == target.id }
                        }
                    }
                }) {
                    Text("Move to Trash")
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmTrashItem = null }) { Text("Cancel") }
            }
        )
    }

    if (confirmTrashSelection && selectedItems.isNotEmpty()) {
        AlertDialog(
            onDismissRequest = { confirmTrashSelection = false },
            title = {
                Text(
                    "Move ${selectedItems.size} item${if (selectedItems.size == 1) "" else "s"} to Trash?"
                )
            },
            text = { Text("They can be restored from the Trash tab or permanently deleted later.") },
            confirmButton = {
                TextButton(onClick = {
                    confirmTrashSelection = false
                    trashSelected()
                }) {
                    Text("Move to Trash")
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmTrashSelection = false }) { Text("Cancel") }
            }
        )
    }
}
