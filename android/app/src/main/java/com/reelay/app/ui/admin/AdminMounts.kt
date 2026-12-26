package com.reelay.app.ui.admin

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.Block
import androidx.compose.material.icons.rounded.CheckCircle
import androidx.compose.material.icons.rounded.Delete
import androidx.compose.material.icons.rounded.Edit
import androidx.compose.material.icons.rounded.ErrorOutline
import androidx.compose.material.icons.rounded.MoreVert
import androidx.compose.material.icons.rounded.SdStorage
import androidx.compose.material.icons.rounded.SwapHoriz
import androidx.compose.material.icons.rounded.Usb
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.reelay.app.core.AdminMountDto
import com.reelay.app.core.AdminMountJobDto
import com.reelay.app.ui.components.formatBytes
import java.text.NumberFormat

@Composable
internal fun MountsTabContent(
    mounts: List<AdminMountDto>,
    loading: Boolean,
    job: AdminMountJobDto?,
    onDismissJob: () -> Unit,
    onAddMount: () -> Unit,
    onRename: (AdminMountDto) -> Unit,
    onToggleEnabled: (AdminMountDto) -> Unit,
    onTransfer: (AdminMountDto) -> Unit,
    onRemove: (AdminMountDto) -> Unit
) {
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        if (job != null) {
            item(key = "mount-job") {
                MountJobCard(job = job, onDismiss = onDismissJob)
            }
        }
        when {
            loading && mounts.isEmpty() -> {
                item(key = "mount-loading") {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(32.dp),
                        contentAlignment = Alignment.Center
                    ) {
                        CircularProgressIndicator(strokeWidth = 2.dp)
                    }
                }
            }
            mounts.isEmpty() -> {
                item(key = "mount-empty") {
                    EmptyMountsCard(onAddMount = onAddMount)
                }
            }
            else -> {
                item(key = "mounts-info") {
                    Text(
                        "Files are placed on the enabled mount with the most free space. Users always see one combined gallery.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
                items(mounts, key = { it.id }) { mount ->
                    MountCard(
                        mount = mount,
                        onRename = { onRename(mount) },
                        onToggleEnabled = { onToggleEnabled(mount) },
                        onTransfer = { onTransfer(mount) },
                        onRemove = { onRemove(mount) }
                    )
                }
            }
        }
    }
}

@Composable
private fun EmptyMountsCard(onAddMount: () -> Unit) {
    Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(18.dp),
        color = MaterialTheme.colorScheme.surface,
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.45f))
    ) {
        Column(
            modifier = Modifier.padding(24.dp),
            horizontalAlignment = Alignment.CenterHorizontally
        ) {
            Box(
                modifier = Modifier
                    .size(52.dp)
                    .background(MaterialTheme.colorScheme.primary.copy(alpha = 0.12f), CircleShape),
                contentAlignment = Alignment.Center
            ) {
                Icon(
                    Icons.Rounded.Usb,
                    contentDescription = null,
                    tint = MaterialTheme.colorScheme.primary,
                    modifier = Modifier.size(28.dp)
                )
            }
            Spacer(Modifier.height(12.dp))
            Text("No storage mounts yet", style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(6.dp))
            Text(
                "Mount the USB drives in Linux first, then add their mount paths here. Reelay stores files in <mount>/reelay and keeps one combined gallery for users.",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            Spacer(Modifier.height(12.dp))
            OutlinedButton(onClick = onAddMount) {
                Icon(Icons.Rounded.Add, contentDescription = null)
                Spacer(Modifier.width(6.dp))
                Text("Add mount")
            }
        }
    }
}

@Composable
private fun MountCard(
    mount: AdminMountDto,
    onRename: () -> Unit,
    onToggleEnabled: () -> Unit,
    onTransfer: () -> Unit,
    onRemove: () -> Unit
) {
    var menuOpen by remember { mutableStateOf(false) }
    val primary = MaterialTheme.colorScheme.primary
    val surfaceVariant = MaterialTheme.colorScheme.surfaceVariant
    val onSurfaceVariant = MaterialTheme.colorScheme.onSurfaceVariant
    val error = MaterialTheme.colorScheme.error
    val diskUsed = (mount.totalBytes - mount.availBytes).coerceAtLeast(0L)
    val diskFraction = if (mount.totalBytes > 0L) {
        (diskUsed.toFloat() / mount.totalBytes.toFloat()).coerceIn(0f, 1f)
    } else {
        0f
    }

    Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(18.dp),
        color = MaterialTheme.colorScheme.surface,
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.45f))
    ) {
        Column(Modifier.fillMaxWidth().padding(16.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box(
                    modifier = Modifier
                        .size(44.dp)
                        .background(primary.copy(alpha = 0.14f), CircleShape),
                    contentAlignment = Alignment.Center
                ) {
                    Icon(
                        Icons.Rounded.Usb,
                        contentDescription = null,
                        tint = primary,
                        modifier = Modifier.size(24.dp)
                    )
                }
                Spacer(Modifier.width(12.dp))
                Column(Modifier.weight(1f)) {
                    Text(
                        mount.label,
                        style = MaterialTheme.typography.titleMedium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                    Text(
                        mount.path,
                        style = MaterialTheme.typography.bodySmall,
                        color = onSurfaceVariant,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis
                    )
                }
                Box {
                    IconButton(onClick = { menuOpen = true }) {
                        Icon(Icons.Rounded.MoreVert, contentDescription = "Mount actions")
                    }
                    DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                        DropdownMenuItem(
                            text = { Text("Rename") },
                            leadingIcon = { Icon(Icons.Rounded.Edit, contentDescription = null) },
                            enabled = !mount.busy,
                            onClick = {
                                menuOpen = false
                                onRename()
                            }
                        )
                        DropdownMenuItem(
                            text = {
                                Text(if (mount.enabled) "Disable for new uploads" else "Enable for new uploads")
                            },
                            leadingIcon = {
                                Icon(
                                    if (mount.enabled) Icons.Rounded.Block else Icons.Rounded.CheckCircle,
                                    contentDescription = null
                                )
                            },
                            enabled = !mount.busy,
                            onClick = {
                                menuOpen = false
                                onToggleEnabled()
                            }
                        )
                        DropdownMenuItem(
                            text = { Text("Remove from Reelay") },
                            leadingIcon = {
                                Icon(
                                    Icons.Rounded.Delete,
                                    contentDescription = null,
                                    tint = error
                                )
                            },
                            enabled = !mount.busy && mount.online,
                            onClick = {
                                menuOpen = false
                                onRemove()
                            }
                        )
                    }
                }
            }

            Spacer(Modifier.height(10.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                MountBadge(
                    text = if (mount.online) "Online" else "Offline",
                    background = if (mount.online) primary.copy(alpha = 0.12f) else error.copy(alpha = 0.12f),
                    content = if (mount.online) primary else error
                )
                MountBadge(
                    text = if (mount.enabled) "Enabled" else "Disabled",
                    background = if (mount.enabled) surfaceVariant else error.copy(alpha = 0.12f),
                    content = if (mount.enabled) onSurfaceVariant else error
                )
                if (mount.busy) {
                    MountBadge(
                        text = "Transferring",
                        background = primary.copy(alpha = 0.12f),
                        content = primary
                    )
                }
            }

            Spacer(Modifier.height(12.dp))
            if (mount.online) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        "Disk usage",
                        style = MaterialTheme.typography.bodySmall,
                        color = onSurfaceVariant,
                        modifier = Modifier.weight(1f)
                    )
                    Text(
                        "${formatBytes(mount.availBytes)} free of ${formatBytes(mount.totalBytes)}",
                        style = MaterialTheme.typography.bodySmall,
                        color = onSurfaceVariant
                    )
                }
                Spacer(Modifier.height(4.dp))
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(6.dp)
                        .clip(RoundedCornerShape(3.dp))
                        .background(surfaceVariant)
                ) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth(diskFraction)
                            .height(6.dp)
                            .background(
                                if (diskFraction >= 0.9f) error else primary,
                                RoundedCornerShape(3.dp)
                            )
                    )
                }
            } else {
                Text(
                    "Offline — reconnect the USB drive. Reelay will not write into an unmounted directory.",
                    style = MaterialTheme.typography.bodySmall,
                    color = error
                )
            }
            Spacer(Modifier.height(8.dp))
            Text(
                "Reelay data ${formatBytes(mount.usedBytes)} · ${formatMountCount(mount.mediaCount)} ${if (mount.mediaCount == 1L) "file" else "files"}",
                style = MaterialTheme.typography.bodySmall,
                color = onSurfaceVariant
            )

            Spacer(Modifier.height(10.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically
            ) {
                OutlinedButton(
                    onClick = onTransfer,
                    enabled = mount.online && !mount.busy && mount.mediaCount > 0
                ) {
                    Icon(Icons.Rounded.SwapHoriz, contentDescription = null)
                    Spacer(Modifier.width(6.dp))
                    Text(
                        when {
                            mount.mediaCount == 0L -> "No files to transfer"
                            mount.busy -> "Transferring..."
                            else -> "Transfer files"
                        }
                    )
                }
            }
        }
    }
}

@Composable
private fun MountBadge(
    text: String,
    background: Color,
    content: Color
) {
    Surface(
        shape = RoundedCornerShape(99.dp),
        color = background,
        contentColor = content
    ) {
        Text(
            text = text,
            modifier = Modifier.padding(horizontal = 8.dp, vertical = 3.dp),
            style = MaterialTheme.typography.bodySmall,
            maxLines = 1
        )
    }
}

@Composable
private fun MountJobCard(
    job: AdminMountJobDto,
    onDismiss: () -> Unit
) {
    val running = job.state == "running"
    val failed = job.state == "failed"
    val completed = job.state == "completed"
    val title = when (job.kind) {
        "transfer" -> "Transferring files"
        "remove" -> "Removing mount"
        else -> "Storage operation"
    }
    val fraction = when {
        job.totalBytes > 0 -> (job.completedBytes.toFloat() / job.totalBytes.toFloat()).coerceIn(0f, 1f)
        job.totalFiles > 0 -> (job.completedFiles.toFloat() / job.totalFiles.toFloat()).coerceIn(0f, 1f)
        completed -> 1f
        else -> 0f
    }

    Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(18.dp),
        color = MaterialTheme.colorScheme.surface,
        border = BorderStroke(
            1.dp,
            if (failed) {
                MaterialTheme.colorScheme.error.copy(alpha = 0.55f)
            } else {
                MaterialTheme.colorScheme.outline.copy(alpha = 0.45f)
            }
        )
    ) {
        Column(Modifier.fillMaxWidth().padding(16.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(
                    if (failed) Icons.Rounded.ErrorOutline else Icons.Rounded.SdStorage,
                    contentDescription = null,
                    tint = if (failed) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.primary
                )
                Spacer(Modifier.width(8.dp))
                Column(Modifier.weight(1f)) {
                    Text(title, style = MaterialTheme.typography.titleMedium)
                    Text(
                        job.mountLabel,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                }
                if (!running) {
                    TextButton(onClick = onDismiss) { Text("Dismiss") }
                }
            }
            Spacer(Modifier.height(10.dp))
            LinearProgressIndicator(
                progress = { fraction },
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(6.dp))
            Text(
                if (job.totalFiles > 0L) {
                    "${formatMountCount(job.completedFiles)} / ${formatMountCount(job.totalFiles)} files · ${formatBytes(job.completedBytes)} of ${formatBytes(job.totalBytes)}"
                } else {
                    "No files on this mount"
                },
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            when {
                failed -> {
                    Spacer(Modifier.height(6.dp))
                    Text(
                        job.error.ifBlank { "The storage operation failed." },
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.error
                    )
                }
                completed -> {
                    Spacer(Modifier.height(6.dp))
                    Text(
                        "Completed.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.primary
                    )
                }
                else -> {
                    Spacer(Modifier.height(6.dp))
                    Text(
                        "Running on the server. You can leave this screen; it will keep going.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
            }
        }
    }
}

@Composable
internal fun AddMountDialog(
    onDismiss: () -> Unit,
    onAdd: (label: String, path: String) -> Unit
) {
    var label by remember { mutableStateOf("") }
    var path by remember { mutableStateOf("") }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Add storage mount") },
        text = {
            Column(
                modifier = Modifier.verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Text(
                    "Mount the USB drive in Linux first. Reelay requires a real mount point and stores files in <mount>/reelay.",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                OutlinedTextField(
                    value = label,
                    onValueChange = { label = it },
                    label = { Text("Mount label") },
                    placeholder = { Text("USB 1") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                OutlinedTextField(
                    value = path,
                    onValueChange = { path = it },
                    label = { Text("Mount path") },
                    placeholder = { Text("/mnt/usb1") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
            }
        },
        confirmButton = {
            TextButton(
                enabled = label.isNotBlank() && path.isNotBlank(),
                onClick = { onAdd(label, path) }
            ) { Text("Add mount") }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("Cancel") }
        }
    )
}

@Composable
internal fun RenameMountDialog(
    mount: AdminMountDto,
    onDismiss: () -> Unit,
    onRename: (String) -> Unit
) {
    var label by remember(mount.id) { mutableStateOf(mount.label) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Rename mount") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(
                    mount.path,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    fontFamily = FontFamily.Monospace
                )
                OutlinedTextField(
                    value = label,
                    onValueChange = { label = it },
                    label = { Text("Mount label") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
            }
        },
        confirmButton = {
            TextButton(
                enabled = label.isNotBlank(),
                onClick = { onRename(label) }
            ) { Text("Save") }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("Cancel") }
        }
    )
}

@Composable
internal fun MountActionDialog(
    mount: AdminMountDto,
    remove: Boolean,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit
) {
    val actionText = if (remove) {
        "Reelay will transfer all files to the other enabled mounts, then remove this mount registration. It will not unmount the Linux filesystem; you still need to unmount or eject the drive yourself."
    } else {
        "Reelay will move all files from this mount to the other enabled mounts with the most free space. The mount stays registered, and new uploads to it pause until the transfer finishes."
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = {
            Text(
                if (remove) {
                    "Remove ${mount.label} from Reelay?"
                } else {
                    "Transfer files off ${mount.label}?"
                }
            )
        },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(actionText)
                if (mount.mediaCount == 0L) {
                    Text(
                        "This mount has no media files.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                } else {
                    Text(
                        "${formatMountCount(mount.mediaCount)} files, ${formatBytes(mount.usedBytes)}.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
                Text(
                    "If there is not enough free space on the other mounts, the operation stops safely and this mount remains.",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        },
        confirmButton = {
            TextButton(onClick = onConfirm) {
                Text(
                    if (remove) "Transfer and remove" else "Start transfer",
                    color = if (remove) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.primary
                )
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("Cancel") }
        }
    )
}

private fun formatMountCount(value: Long): String = NumberFormat.getIntegerInstance().format(value)
