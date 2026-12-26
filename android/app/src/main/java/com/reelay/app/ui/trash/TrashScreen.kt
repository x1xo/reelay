package com.reelay.app.ui.trash

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.DeleteOutline
import androidx.compose.material.icons.rounded.RestoreFromTrash
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.reelay.app.core.ApiClient
import com.reelay.app.core.MediaItemDto
import com.reelay.app.ui.components.EmptyPlaceholder
import com.reelay.app.ui.components.MediaGridTile
import com.reelay.app.ui.components.MediaLightboxDialog
import com.reelay.app.ui.components.MediaSelectionToolbar
import com.reelay.app.ui.components.rememberDragSelectionModifier
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

@Composable
fun TrashScreen(apiClient: ApiClient) {
    val scope = rememberCoroutineScope()
    val gridState = rememberLazyGridState()
    val snackbarHostState = remember { SnackbarHostState() }
    var items by remember { mutableStateOf<List<MediaItemDto>>(emptyList()) }
    var loading by remember { mutableStateOf(true) }
    var errorMsg by remember { mutableStateOf<String?>(null) }
    var selectedItem by remember { mutableStateOf<MediaItemDto?>(null) }
    var confirmPermanentItem by remember { mutableStateOf<MediaItemDto?>(null) }
    var confirmEmptyTrash by remember { mutableStateOf(false) }
    var selectedIds by remember { mutableStateOf<Set<String>>(emptySet()) }
    var operationLabel by remember { mutableStateOf<String?>(null) }
    var confirmPermanentSelection by remember { mutableStateOf(false) }

    val selectedItems = remember(items, selectedIds) { items.filter { it.id in selectedIds } }
    val selectionActive = selectedItems.isNotEmpty()
    val busy = operationLabel != null
    val gridRows = remember(items) { items.chunked(3) }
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
        enabled = operationLabel == null,
        onSelect = { ids ->
            if (operationLabel == null) {
                val next = selectedIds + ids
                if (next.size != selectedIds.size) selectedIds = next
            }
        }
    )

    fun showMessage(message: String, long: Boolean = false) {
        scope.launch {
            snackbarHostState.currentSnackbarData?.dismiss()
            snackbarHostState.showSnackbar(
                message = message,
                duration = if (long) SnackbarDuration.Long else SnackbarDuration.Short
            )
        }
    }

    fun loadTrash() {
        scope.launch {
            loading = true
            errorMsg = null
            runCatching { apiClient.listMedia(cursor = null, limit = 100, trashed = true) }
                .onSuccess { items = it.items }
                .onFailure { errorMsg = it.message ?: "Failed to load trash" }
            loading = false
        }
    }

    fun restoreSelected() {
        val targets = selectedItems
        if (targets.isEmpty() || busy) return
        scope.launch {
            operationLabel = "Restoring ${targets.size} item${if (targets.size == 1) "" else "s"}…"
            try {
                apiClient.restoreMediaBulk(targets.map { it.id })
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showMessage(
                    "Could not restore ${targets.size} item${if (targets.size == 1) "" else "s"}" +
                        (e.message?.take(120)?.let { ": $it" } ?: ""),
                    long = true
                )
                return@launch
            } finally {
                operationLabel = null
            }
            val ids = targets.mapTo(HashSet()) { it.id }
            items = items.filterNot { it.id in ids }
            selectedIds = emptySet()
            showMessage("Restored ${targets.size} item${if (targets.size == 1) "" else "s"}")
        }
    }

    fun deleteSelectedForever() {
        val targets = selectedItems
        if (targets.isEmpty() || busy) return
        scope.launch {
            operationLabel =
                "Deleting ${targets.size} item${if (targets.size == 1) "" else "s"} permanently…"
            try {
                apiClient.deleteMediaPermanentlyBulk(targets.map { it.id })
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                showMessage(
                    "Could not delete ${targets.size} item${if (targets.size == 1) "" else "s"}" +
                        (e.message?.take(120)?.let { ": $it" } ?: ""),
                    long = true
                )
                return@launch
            } finally {
                operationLabel = null
            }
            val ids = targets.mapTo(HashSet()) { it.id }
            items = items.filterNot { it.id in ids }
            selectedIds = emptySet()
            showMessage(
                "Permanently deleted ${targets.size} item${if (targets.size == 1) "" else "s"}"
            )
        }
    }

    LaunchedEffect(Unit) { loadTrash() }

    LaunchedEffect(items) {
        if (selectedIds.isNotEmpty()) {
            val present = items.mapTo(HashSet()) { it.id }
            val remaining = selectedIds.intersect(present)
            if (remaining.size != selectedIds.size) selectedIds = remaining
        }
    }

    BackHandler(enabled = selectionActive) {
        if (!busy) selectedIds = emptySet()
    }

    Box(Modifier.fillMaxSize()) {
        Column(Modifier.fillMaxSize()) {
            if (selectionActive) {
                MediaSelectionToolbar(
                    selectedCount = selectedItems.size,
                    busy = busy,
                    onClose = { selectedIds = emptySet() },
                    progressText = operationLabel
                ) {
                    IconButton(
                        onClick = { restoreSelected() },
                        enabled = !busy && selectedItems.isNotEmpty()
                    ) {
                        Icon(
                            Icons.Rounded.RestoreFromTrash,
                            contentDescription = "Restore selected"
                        )
                    }
                    IconButton(
                        onClick = { confirmPermanentSelection = true },
                        enabled = !busy && selectedItems.isNotEmpty()
                    ) {
                        Icon(
                            Icons.Rounded.DeleteOutline,
                            contentDescription = "Delete selected permanently"
                        )
                    }
                }
            } else if (items.isNotEmpty()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 16.dp, vertical = 6.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text(
                        "${items.size} item${if (items.size == 1) "" else "s"} in Trash",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                    TextButton(onClick = { confirmEmptyTrash = true }) {
                        Text("Empty Trash", color = MaterialTheme.colorScheme.error)
                    }
                }
            }

            Box(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
            ) {
                when {
                    loading -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(strokeWidth = 2.dp)
                    }
                    errorMsg != null -> EmptyPlaceholder("Unable to load Trash", errorMsg!!)
                    items.isEmpty() -> EmptyPlaceholder(
                        "Trash is empty",
                        "Soft-deleted items appear here so you can restore them or delete them permanently."
                    )
                    else -> {
                        LazyVerticalGrid(
                            columns = GridCells.Fixed(3),
                            state = gridState,
                            contentPadding = PaddingValues(4.dp),
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            verticalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .fillMaxSize()
                                .then(dragSelectionModifier)
                        ) {
                            items(items, key = { it.id }) { media ->
                                MediaGridTile(
                                    item = media,
                                    thumbnailUrl = apiClient.mediaThumbnailUrl(media.id),
                                    selected = media.id in selectedIds,
                                    selectionMode = selectionActive,
                                    onClick = {
                                        if (!busy) {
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
                                        if (!busy) selectedIds = selectedIds + media.id
                                    }
                                )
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
            isTrashed = true,
            onDismiss = { selectedItem = null },
            onRestore = {
                val target = item
                selectedItem = null
                scope.launch {
                    runCatching { apiClient.restoreMedia(target.id) }.onSuccess {
                        items = items.filterNot { it.id == target.id }
                    }
                }
            },
            onDeletePermanently = { confirmPermanentItem = item }
        )
    }

    confirmPermanentItem?.let { item ->
        AlertDialog(
            onDismissRequest = { confirmPermanentItem = null },
            title = { Text("Delete permanently?") },
            text = { Text("\"${item.originalFilename}\" will be permanently erased from the server. This cannot be undone.") },
            confirmButton = {
                TextButton(onClick = {
                    val target = item
                    confirmPermanentItem = null
                    selectedItem = null
                    scope.launch {
                        runCatching { apiClient.deleteMediaPermanently(target.id) }.onSuccess {
                            items = items.filterNot { it.id == target.id }
                        }
                    }
                }) {
                    Text("Delete forever", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmPermanentItem = null }) { Text("Cancel") }
            }
        )
    }

    if (confirmPermanentSelection && selectedItems.isNotEmpty()) {
        AlertDialog(
            onDismissRequest = { confirmPermanentSelection = false },
            title = {
                Text(
                    "Delete ${selectedItems.size} item${if (selectedItems.size == 1) "" else "s"} permanently?"
                )
            },
            text = { Text("They will be permanently erased from the server. This cannot be undone.") },
            confirmButton = {
                TextButton(onClick = {
                    confirmPermanentSelection = false
                    deleteSelectedForever()
                }) {
                    Text("Delete forever", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmPermanentSelection = false }) { Text("Cancel") }
            }
        )
    }

    if (confirmEmptyTrash) {
        AlertDialog(
            onDismissRequest = { confirmEmptyTrash = false },
            title = { Text("Empty Trash?") },
            text = { Text("All ${items.size} items in Trash will be permanently erased from the server. This cannot be undone.") },
            confirmButton = {
                TextButton(onClick = {
                    confirmEmptyTrash = false
                    scope.launch {
                        runCatching { apiClient.emptyTrash() }.onSuccess {
                            items = emptyList()
                        }
                    }
                }) {
                    Text("Empty Trash", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmEmptyTrash = false }) { Text("Cancel") }
            }
        )
    }
}
