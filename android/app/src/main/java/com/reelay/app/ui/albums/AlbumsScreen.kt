package com.reelay.app.ui.albums

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.grid.rememberLazyGridState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.DeleteOutline
import androidx.compose.material.icons.rounded.Sync
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import coil.compose.AsyncImage
import com.reelay.app.core.AlbumDto
import com.reelay.app.core.ApiClient
import com.reelay.app.core.ApiException
import com.reelay.app.ui.components.EmptyPlaceholder
import com.reelay.app.ui.components.MediaSelectionToolbar
import com.reelay.app.ui.components.rememberDragSelectionModifier
import com.reelay.app.ui.gallery.GalleryScreen
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun AlbumsScreen(apiClient: ApiClient) {
    val scope = rememberCoroutineScope()
    val snackbarHostState = remember { SnackbarHostState() }
    val albumGridState = rememberLazyGridState()
    var albums by remember { mutableStateOf<List<AlbumDto>>(emptyList()) }
    var loading by remember { mutableStateOf(true) }
    var errorMsg by remember { mutableStateOf<String?>(null) }
    var openAlbum by remember { mutableStateOf<AlbumDto?>(null) }
    var showCreateDialog by remember { mutableStateOf(false) }
    var newAlbumName by remember { mutableStateOf("") }
    var albumToDelete by remember { mutableStateOf<AlbumDto?>(null) }
    var selectedAlbumIds by remember { mutableStateOf<Set<String>>(emptySet()) }
    var operationLabel by remember { mutableStateOf<String?>(null) }
    var confirmDeleteSelection by remember { mutableStateOf(false) }

    val selectedAlbums = remember(albums, selectedAlbumIds) {
        albums.filter { it.id in selectedAlbumIds }
    }
    val selectionActive = selectedAlbums.isNotEmpty()
    val busy = operationLabel != null

    val albumRows = remember(albums) { albums.chunked(2) }
    val albumRowSets = remember(albumRows) {
        albumRows.map { row -> row.mapTo(HashSet()) { it.id } }
    }
    val albumRowForId = remember(albumRowSets) {
        buildMap<String, Int> {
            albumRowSets.forEachIndexed { index, row -> row.forEach { put(it, index) } }
        }
    }
    val albumDragSelectionModifier = rememberDragSelectionModifier(
        gridState = albumGridState,
        rowForId = albumRowForId,
        rows = albumRowSets,
        enabled = operationLabel == null,
        onSelect = { ids ->
            if (operationLabel == null) {
                val next = selectedAlbumIds + ids
                if (next.size != selectedAlbumIds.size) selectedAlbumIds = next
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

    fun loadAlbums(showSpinner: Boolean = true) {
        scope.launch {
            if (showSpinner) loading = true
            errorMsg = null
            runCatching { apiClient.listAlbums() }
                .onSuccess { albums = it.albums }
                .onFailure { errorMsg = it.message ?: "Failed to load albums" }
            loading = false
        }
    }

    fun deleteAlbums(targets: List<AlbumDto>) {
        if (targets.isEmpty() || operationLabel != null) return
        scope.launch {
            operationLabel =
                "Deleting ${targets.size} album${if (targets.size == 1) "" else "s"}…"
            val result = try {
                apiClient.deleteAlbums(targets.map { it.id })
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val message = if (e is ApiException && (e.statusCode == 404 || e.statusCode == 405)) {
                    "Server update required to delete albums."
                } else {
                    "Could not delete ${targets.size} album${if (targets.size == 1) "" else "s"}" +
                        (e.message?.take(120)?.let { ": $it" } ?: "")
                }
                showMessage(message, long = true)
                return@launch
            } finally {
                operationLabel = null
            }

            val ids = targets.mapTo(HashSet()) { it.id }
            albums = albums.filterNot { it.id in ids }
            selectedAlbumIds = emptySet()
            val current = openAlbum
            if (current != null && current.id in ids) openAlbum = null
            loadAlbums(showSpinner = false)

            val message = buildString {
                append("Deleted ${result.deletedCount} album${if (result.deletedCount == 1) "" else "s"}")
                append(
                    ", moved ${result.mediaTrashedCount} item" +
                        "${if (result.mediaTrashedCount == 1) "" else "s"} to Trash"
                )
                if (result.syncedSuppressedCount > 0) {
                    append(
                        "; ${result.syncedSuppressedCount} synced folder" +
                            "${if (result.syncedSuppressedCount == 1) "" else "s"} will no longer sync"
                    )
                }
                if (result.skippedCount > 0) {
                    append("; ${result.skippedCount} skipped")
                }
            }
            showMessage(message, long = result.syncedSuppressedCount > 0 || result.skippedCount > 0)
        }
    }

    LaunchedEffect(Unit) { loadAlbums() }

    LaunchedEffect(albums) {
        if (selectedAlbumIds.isNotEmpty()) {
            val present = albums.mapTo(HashSet()) { it.id }
            val remaining = selectedAlbumIds.intersect(present)
            if (remaining.size != selectedAlbumIds.size) selectedAlbumIds = remaining
        }
    }

    BackHandler(enabled = selectionActive) {
        if (!busy) selectedAlbumIds = emptySet()
    }

    Box(Modifier.fillMaxSize()) {
        val current = openAlbum
        if (current != null) {
            Column(Modifier.fillMaxSize()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 4.dp, vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        IconButton(onClick = {
                            openAlbum = null
                            loadAlbums(showSpinner = false)
                        }) {
                            Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "Back")
                        }
                        Column {
                            Text(current.name, style = MaterialTheme.typography.titleMedium)
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                if (current.kind == "synced") {
                                    Icon(
                                        Icons.Rounded.Sync,
                                        contentDescription = "Synced from phone",
                                        tint = MaterialTheme.colorScheme.primary,
                                        modifier = Modifier.size(14.dp)
                                    )
                                    Spacer(Modifier.width(4.dp))
                                }
                                Text(
                                    if (current.kind == "synced") "Synced from phone" else "Custom album",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                        }
                    }
                    IconButton(
                        onClick = { albumToDelete = current },
                        enabled = operationLabel == null
                    ) {
                        if (operationLabel != null) {
                            CircularProgressIndicator(
                                modifier = Modifier.size(20.dp),
                                strokeWidth = 2.dp
                            )
                        } else {
                            Icon(Icons.Rounded.DeleteOutline, contentDescription = "Delete album")
                        }
                    }
                }
                GalleryScreen(apiClient = apiClient, albumId = current.id)
            }
        } else {
            Column(Modifier.fillMaxSize()) {
                if (selectionActive) {
                    MediaSelectionToolbar(
                        selectedCount = selectedAlbums.size,
                        busy = busy,
                        onClose = { selectedAlbumIds = emptySet() },
                        progressText = operationLabel
                    ) {
                        IconButton(
                            onClick = { confirmDeleteSelection = true },
                            enabled = !busy && selectedAlbums.isNotEmpty()
                        ) {
                            Icon(
                                Icons.Rounded.DeleteOutline,
                                contentDescription = "Delete selected albums"
                            )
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
                        errorMsg != null -> EmptyPlaceholder("Unable to load albums", errorMsg!!)
                        albums.isEmpty() -> EmptyPlaceholder(
                            "No albums yet",
                            "Synced device folders appear automatically after backup, or tap + to create one."
                        )
                        else -> {
                            LazyVerticalGrid(
                                columns = GridCells.Fixed(2),
                                state = albumGridState,
                                contentPadding = PaddingValues(14.dp),
                                horizontalArrangement = Arrangement.spacedBy(12.dp),
                                verticalArrangement = Arrangement.spacedBy(14.dp),
                                modifier = Modifier
                                    .fillMaxSize()
                                    .then(albumDragSelectionModifier)
                            ) {
                                items(albums, key = { it.id }) { album ->
                                    AlbumTile(
                                        album = album,
                                        thumbnailUrl = album.coverMediaId?.let {
                                            apiClient.mediaThumbnailUrl(it)
                                        },
                                        selected = album.id in selectedAlbumIds,
                                        selectionActive = selectionActive,
                                        onClick = {
                                            if (operationLabel == null) {
                                                if (selectionActive) {
                                                    selectedAlbumIds = if (album.id in selectedAlbumIds) {
                                                        selectedAlbumIds - album.id
                                                    } else {
                                                        selectedAlbumIds + album.id
                                                    }
                                                } else {
                                                    openAlbum = album
                                                }
                                            }
                                        },
                                        onLongClick = {
                                            if (operationLabel == null) {
                                                selectedAlbumIds = selectedAlbumIds + album.id
                                            }
                                        }
                                    )
                                }
                            }
                        }
                    }

                    if (!selectionActive) {
                        FloatingActionButton(
                            onClick = { newAlbumName = ""; showCreateDialog = true },
                            containerColor = MaterialTheme.colorScheme.primary,
                            contentColor = MaterialTheme.colorScheme.onPrimary,
                            modifier = Modifier
                                .align(Alignment.BottomEnd)
                                .padding(18.dp)
                        ) {
                            Icon(Icons.Rounded.Add, contentDescription = "Create album")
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

    if (showCreateDialog) {
        AlertDialog(
            onDismissRequest = { showCreateDialog = false },
            title = { Text("New album") },
            text = {
                OutlinedTextField(
                    value = newAlbumName,
                    onValueChange = { newAlbumName = it },
                    label = { Text("Album name") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
            },
            confirmButton = {
                TextButton(
                    enabled = newAlbumName.isNotBlank(),
                    onClick = {
                        val name = newAlbumName.trim()
                        showCreateDialog = false
                        scope.launch {
                            runCatching { apiClient.createAlbum(name) }.onSuccess { loadAlbums() }
                        }
                    }
                ) { Text("Create") }
            },
            dismissButton = {
                TextButton(onClick = { showCreateDialog = false }) { Text("Cancel") }
            }
        )
    }

    albumToDelete?.let { album ->
        AlertDialog(
            onDismissRequest = { albumToDelete = null },
            title = {
                Text(if (album.kind == "synced") "Delete synced album?" else "Delete album?")
            },
            text = { Text(albumDeleteWarning(listOf(album))) },
            confirmButton = {
                TextButton(onClick = {
                    val target = album
                    albumToDelete = null
                    deleteAlbums(listOf(target))
                }) {
                    Text("Delete album", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { albumToDelete = null }) { Text("Cancel") }
            }
        )
    }

    if (confirmDeleteSelection && selectedAlbums.isNotEmpty()) {
        val targets = selectedAlbums
        AlertDialog(
            onDismissRequest = { confirmDeleteSelection = false },
            title = {
                Text(
                    "Delete ${targets.size} album${if (targets.size == 1) "" else "s"}?"
                )
            },
            text = { Text(albumDeleteWarning(targets)) },
            confirmButton = {
                TextButton(onClick = {
                    confirmDeleteSelection = false
                    deleteAlbums(targets)
                }) {
                    Text("Delete album${if (targets.size == 1) "" else "s"}", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmDeleteSelection = false }) { Text("Cancel") }
            }
        )
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun AlbumTile(
    album: AlbumDto,
    thumbnailUrl: String?,
    selected: Boolean,
    selectionActive: Boolean,
    onClick: () -> Unit,
    onLongClick: () -> Unit
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .combinedClickable(onClick = onClick, onLongClick = onLongClick)
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .aspectRatio(1f)
                .clip(RoundedCornerShape(12.dp))
                .background(MaterialTheme.colorScheme.surfaceVariant)
        ) {
            if (thumbnailUrl != null) {
                AsyncImage(
                    model = thumbnailUrl,
                    contentDescription = album.name,
                    contentScale = ContentScale.Crop,
                    modifier = Modifier.fillMaxSize()
                )
            }
            if (album.kind == "synced") {
                Box(
                    modifier = Modifier
                        .align(Alignment.TopStart)
                        .padding(8.dp)
                        .size(26.dp)
                        .background(Color.Black.copy(alpha = 0.55f), CircleShape),
                    contentAlignment = Alignment.Center
                ) {
                    Icon(
                        Icons.Rounded.Sync,
                        contentDescription = "Synced from phone",
                        tint = Color.White,
                        modifier = Modifier.size(16.dp)
                    )
                }
            }
            if (selectionActive) {
                if (selected) {
                    Box(
                        modifier = Modifier
                            .fillMaxSize()
                            .background(Color.Black.copy(alpha = 0.28f))
                    )
                    Box(
                        modifier = Modifier
                            .align(Alignment.TopEnd)
                            .padding(8.dp)
                            .size(26.dp)
                            .background(MaterialTheme.colorScheme.primary, CircleShape),
                        contentAlignment = Alignment.Center
                    ) {
                        Icon(
                            Icons.Rounded.Check,
                            contentDescription = "Selected",
                            tint = MaterialTheme.colorScheme.onPrimary,
                            modifier = Modifier.size(16.dp)
                        )
                    }
                } else {
                    Box(
                        modifier = Modifier
                            .align(Alignment.TopEnd)
                            .padding(8.dp)
                            .size(26.dp)
                            .background(Color.Black.copy(alpha = 0.35f), CircleShape)
                            .border(2.dp, Color.White, CircleShape)
                    )
                }
            }
        }
        Spacer(Modifier.height(6.dp))
        Text(
            text = album.name,
            style = MaterialTheme.typography.titleMedium,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
        Text(
            text = "${album.itemCount} items · ${if (album.kind == "synced") "Folder" else "Album"}",
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
    }
}

private fun albumDeleteWarning(albums: List<AlbumDto>): String {
    val base = if (albums.size == 1) {
        "Deleting this album will move all of its photos and videos to Trash. " +
            "The album itself cannot be restored; the photos and videos can be restored from Trash."
    } else {
        "Deleting these albums will move all of their photos and videos to Trash. " +
            "The albums themselves cannot be restored; the photos and videos can be restored from Trash."
    }
    val syncedCount = albums.count { it.kind == "synced" }
    if (syncedCount == 0) return base
    val syncWarning = if (albums.size == 1) {
        "This album is automatically synced from your phone's gallery. " +
            "After deletion it will no longer be synced."
    } else {
        "$syncedCount of these albums are automatically synced from your phone's gallery. " +
            "After deletion they will no longer be synced."
    }
    return "$base\n\n$syncWarning"
}
