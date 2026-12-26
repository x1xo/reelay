package com.reelay.app.ui.settings

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.Logout
import androidx.compose.material.icons.rounded.AdminPanelSettings
import androidx.compose.material.icons.rounded.ErrorOutline
import androidx.compose.material.icons.rounded.FolderOpen
import androidx.compose.material.icons.rounded.Pause
import androidx.compose.material.icons.rounded.PlayArrow
import androidx.compose.material.icons.rounded.Sync
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import com.reelay.app.core.ApiClient
import com.reelay.app.core.MediaReader
import com.reelay.app.core.SecureStore
import com.reelay.app.data.SyncCounts
import com.reelay.app.data.SyncRepository
import com.reelay.app.sync.SyncController
import com.reelay.app.sync.SyncScheduler
import com.reelay.app.ui.components.formatBytes
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
fun SettingsScreen(
    secureStore: SecureStore,
    apiClient: ApiClient,
    syncRepository: SyncRepository,
    onOpenAdmin: () -> Unit,
    onSignedOut: () -> Unit
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    val session by secureStore.sessionFlow.collectAsState()
    val settings by secureStore.settingsFlow.collectAsState()
    val progress by syncRepository.progressFlow.collectAsState()
    val counts by syncRepository.countsFlow.collectAsState(initial = SyncCounts())
    val failedUploads by syncRepository.failedFlow.collectAsState(initial = emptyList())

    var hasMediaPerm by remember { mutableStateOf(MediaReader.hasMediaReadPermission(context)) }
    var hasLocPerm by remember { mutableStateOf(MediaReader.hasMediaLocationPermission(context)) }
    var showFolderDialog by remember { mutableStateOf(false) }
    var availableFolders by remember { mutableStateOf<List<String>>(emptyList()) }
    var tempSelectedFolders by remember { mutableStateOf(settings.selectedFolders) }
    var confirmSignOut by remember { mutableStateOf(false) }
    var hasNotifPermission by remember { mutableStateOf(hasNotificationPermission(context)) }
    var pendingResumeAfterPermission by remember { mutableStateOf(false) }

    val permLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestMultiplePermissions()
    ) {
        hasMediaPerm = MediaReader.hasMediaReadPermission(context)
        hasLocPerm = MediaReader.hasMediaLocationPermission(context)
        if (hasMediaPerm) {
            SyncScheduler.configureAll(context, secureStore.currentSettings())
        }
    }

    val notifPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) {
        hasNotifPermission = hasNotificationPermission(context)
        if (pendingResumeAfterPermission) {
            pendingResumeAfterPermission = false
            SyncController.requestResumeAndStart(context)
        } else {
            // Start regardless of the answer; without permission the sync still runs,
            // but Android will not show the foreground notification.
            SyncScheduler.triggerManualSync(context)
        }
    }

    val startSync: () -> Unit = {
        if (!hasMediaPerm) {
            permLauncher.launch(MediaReader.requiredMediaPermissions())
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !hasNotifPermission) {
            pendingResumeAfterPermission = false
            notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        } else {
            // Runs as foreground WorkManager work, so it survives tab changes and backgrounding.
            SyncScheduler.triggerManualSync(context)
        }
    }

    val pauseSync: () -> Unit = {
        SyncController.requestPause(context)
    }

    val resumeSync: () -> Unit = {
        if (!hasMediaPerm) {
            permLauncher.launch(MediaReader.requiredMediaPermissions())
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !hasNotifPermission) {
            pendingResumeAfterPermission = true
            notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        } else {
            SyncController.requestResumeAndStart(context)
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 16.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp)
    ) {
        // Server & account summary.
        SectionCard {
            Text(
                text = session?.displayName ?: "Account",
                style = MaterialTheme.typography.titleMedium
            )
            Spacer(Modifier.height(2.dp))
            Text(
                text = session?.serverUrl ?: "",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            if (!session?.email.isNullOrBlank()) {
                Text(
                    text = session!!.email,
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        }

        // Permissions callout if missing read or ACCESS_MEDIA_LOCATION.
        if (!hasMediaPerm || !hasLocPerm) {
            Surface(
                color = MaterialTheme.colorScheme.primaryContainer,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.fillMaxWidth()
            ) {
                Column(Modifier.padding(16.dp)) {
                    Text(
                        text = if (!hasMediaPerm) "Grant media access" else "Enable full EXIF metadata",
                        style = MaterialTheme.typography.titleMedium,
                        color = MaterialTheme.colorScheme.onPrimaryContainer
                    )
                    Spacer(Modifier.height(4.dp))
                    Text(
                        text = "Allow media and location metadata access so uploads preserve GPS coordinates and original EXIF/QuickTime bytes untouched.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onPrimaryContainer
                    )
                    Spacer(Modifier.height(10.dp))
                    Button(
                        onClick = { permLauncher.launch(MediaReader.requiredMediaPermissions()) },
                        shape = RoundedCornerShape(10.dp)
                    ) {
                        Text("Allow permissions")
                    }
                }
            }
        }

        // Sync status & manual trigger.
        SectionCard {
            Text("Backup Status", style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(6.dp))
            Text(
                text = when {
                    settings.syncPaused && progress.running -> "Pausing current upload…"
                    settings.syncPaused -> "Backup paused. Automatic sync is disabled until you resume."
                    progress.running -> "Syncing ${progress.completedInRun}/${progress.totalInRun}: ${progress.currentFile}"
                    else -> settings.lastSyncMessage
                },
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            Spacer(Modifier.height(8.dp))
            Text(
                text = "${counts.synced} backed up · ${counts.pending + counts.uploading} pending · ${counts.failed} failed",
                style = MaterialTheme.typography.bodySmall
            )
            if (progress.running && progress.totalInRun > 0) {
                Spacer(Modifier.height(10.dp))
                LinearProgressIndicator(
                    progress = { progress.completedInRun.toFloat() / progress.totalInRun.coerceAtLeast(1) },
                    modifier = Modifier.fillMaxWidth()
                )
            }
            Spacer(Modifier.height(12.dp))
            when {
                settings.syncPaused -> {
                    Button(
                        onClick = resumeSync,
                        enabled = !progress.running,
                        shape = RoundedCornerShape(10.dp),
                        modifier = Modifier.fillMaxWidth()
                    ) {
                        Icon(
                            if (progress.running) Icons.Rounded.Pause else Icons.Rounded.PlayArrow,
                            contentDescription = null
                        )
                        Spacer(Modifier.width(8.dp))
                        Text(if (progress.running) "Pausing..." else "Resume backup")
                    }
                }

                progress.running -> {
                    OutlinedButton(
                        onClick = pauseSync,
                        shape = RoundedCornerShape(10.dp),
                        modifier = Modifier.fillMaxWidth()
                    ) {
                        Icon(Icons.Rounded.Pause, contentDescription = null)
                        Spacer(Modifier.width(8.dp))
                        Text("Pause upload")
                    }
                }

                else -> {
                    Button(
                        onClick = startSync,
                        shape = RoundedCornerShape(10.dp),
                        modifier = Modifier.fillMaxWidth()
                    ) {
                        Icon(Icons.Rounded.Sync, contentDescription = null)
                        Spacer(Modifier.width(8.dp))
                        Text("Sync Now")
                    }
                }
            }
        }

        // Only shown when something actually failed; each row carries the recorded reason.
        if (failedUploads.isNotEmpty()) {
            SectionCard {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Icon(
                        Icons.Rounded.ErrorOutline,
                        contentDescription = null,
                        tint = MaterialTheme.colorScheme.error
                    )
                    Spacer(Modifier.width(8.dp))
                    Text(
                        "Failed uploads (${failedUploads.size})",
                        style = MaterialTheme.typography.titleMedium,
                        color = MaterialTheme.colorScheme.error,
                        modifier = Modifier.weight(1f)
                    )
                }
                Spacer(Modifier.height(6.dp))
                Text(
                    "These files are still on your phone. The reason each upload failed is shown below.",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                Spacer(Modifier.height(10.dp))
                LazyColumn(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(300.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp)
                ) {
                    items(failedUploads, key = { it.mediaStoreId }) { item ->
                        Column {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(
                                    item.displayName.ifBlank { "Unnamed file" },
                                    style = MaterialTheme.typography.bodyMedium,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f)
                                )
                                Spacer(Modifier.width(8.dp))
                                Text(
                                    formatBytes(item.sizeBytes),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                            Spacer(Modifier.height(2.dp))
                            Text(
                                uploadFailureReason(item.lastError),
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.error
                            )
                        }
                    }
                }
                Spacer(Modifier.height(12.dp))
                OutlinedButton(
                    onClick = startSync,
                    enabled = !progress.running && !settings.syncPaused,
                    shape = RoundedCornerShape(10.dp),
                    modifier = Modifier.fillMaxWidth()
                ) {
                    Icon(Icons.Rounded.Sync, contentDescription = null)
                    Spacer(Modifier.width(8.dp))
                    Text(if (progress.running) "Syncing..." else "Retry failed uploads")
                }
            }
        }

        // Sync rules.
        SectionCard {
            Text("Backup Preferences", style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(6.dp))

            ToggleRow(
                title = "Wi-Fi only",
                subtitle = "Wait for an unmetered connection before auto-uploading",
                checked = settings.wifiOnly,
                onCheckedChange = { checked ->
                    secureStore.updateSettings { it.copy(wifiOnly = checked) }
                    SyncScheduler.configureAll(context, secureStore.currentSettings())
                }
            )
            HorizontalDivider(Modifier.padding(vertical = 8.dp), color = MaterialTheme.colorScheme.outline)

            ToggleRow(
                title = "Charging only",
                subtitle = "Only run automatic backups while plugged in",
                checked = settings.chargingOnly,
                onCheckedChange = { checked ->
                    secureStore.updateSettings { it.copy(chargingOnly = checked) }
                    SyncScheduler.configureAll(context, secureStore.currentSettings())
                }
            )
            HorizontalDivider(Modifier.padding(vertical = 8.dp), color = MaterialTheme.colorScheme.outline)

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clickable {
                        scope.launch {
                            availableFolders = withContext(Dispatchers.IO) { MediaReader.listFolders(context) }
                            tempSelectedFolders = settings.selectedFolders
                            showFolderDialog = true
                        }
                    }
                    .padding(vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween
            ) {
                Column(Modifier.weight(1f)) {
                    Text("Backup folders", style = MaterialTheme.typography.bodyMedium)
                    Text(
                        text = if (settings.selectedFolders.isEmpty()) {
                            "All detected photo & video folders"
                        } else {
                            settings.selectedFolders.sorted().joinToString(", ")
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
                Icon(Icons.Rounded.FolderOpen, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }

        // Safe delete-propagation toggle (strictly OFF by default).
        SectionCard {
            ToggleRow(
                title = "Also delete from server when deleted on phone",
                subtitle = "Off by default. When enabled, deleting a file locally moves the server copy to Trash instead of permanently erasing it.",
                checked = settings.deletePropagationEnabled,
                onCheckedChange = { checked ->
                    secureStore.updateSettings { it.copy(deletePropagationEnabled = checked) }
                }
            )
        }

        // Admin entry (hidden for standard users).
        if (session?.role == "admin") {
            OutlinedButton(
                onClick = onOpenAdmin,
                shape = RoundedCornerShape(12.dp),
                modifier = Modifier.fillMaxWidth()
            ) {
                Icon(Icons.Rounded.AdminPanelSettings, contentDescription = null)
                Spacer(Modifier.width(8.dp))
                Text("Open Admin Console")
            }
        }

        TextButton(
            onClick = { confirmSignOut = true },
            modifier = Modifier.fillMaxWidth()
        ) {
            Icon(Icons.AutoMirrored.Rounded.Logout, contentDescription = null, tint = MaterialTheme.colorScheme.error)
            Spacer(Modifier.width(8.dp))
            Text("Sign out of this device", color = MaterialTheme.colorScheme.error)
        }

        Spacer(Modifier.height(12.dp))
    }

    if (showFolderDialog) {
        AlertDialog(
            onDismissRequest = { showFolderDialog = false },
            title = { Text("Select folders to back up") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    Text(
                        "Leave all unchecked to automatically back up every image and video folder.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                    Spacer(Modifier.height(8.dp))
                    if (availableFolders.isEmpty()) {
                        Text("No folders detected yet. Ensure media permission is granted.", style = MaterialTheme.typography.bodySmall)
                    } else {
                        availableFolders.forEach { folder ->
                            val checked = folder in tempSelectedFolders
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clickable {
                                        tempSelectedFolders = if (checked) {
                                            tempSelectedFolders - folder
                                        } else {
                                            tempSelectedFolders + folder
                                        }
                                    }
                                    .padding(vertical = 4.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Checkbox(
                                    checked = checked,
                                    onCheckedChange = { isChecked ->
                                        tempSelectedFolders = if (isChecked) {
                                            tempSelectedFolders + folder
                                        } else {
                                            tempSelectedFolders - folder
                                        }
                                    }
                                )
                                Text(folder, style = MaterialTheme.typography.bodyMedium)
                            }
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(onClick = {
                    secureStore.updateSettings { it.copy(selectedFolders = tempSelectedFolders) }
                    showFolderDialog = false
                }) { Text("Save") }
            },
            dismissButton = {
                TextButton(onClick = { showFolderDialog = false }) { Text("Cancel") }
            }
        )
    }

    if (confirmSignOut) {
        AlertDialog(
            onDismissRequest = { confirmSignOut = false },
            title = { Text("Sign out?") },
            text = { Text("This device's session will be revoked. Photos already backed up on your server remain untouched.") },
            confirmButton = {
                TextButton(onClick = {
                    confirmSignOut = false
                    scope.launch {
                        SyncScheduler.cancelAll(context)
                        apiClient.logout()
                        onSignedOut()
                    }
                }) { Text("Sign out", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = {
                TextButton(onClick = { confirmSignOut = false }) { Text("Cancel") }
            }
        )
    }
}

@Composable
private fun SectionCard(content: @Composable () -> Unit) {
    Surface(
        shape = RoundedCornerShape(14.dp),
        color = MaterialTheme.colorScheme.surface,
        modifier = Modifier.fillMaxWidth()
    ) {
        Column(Modifier.padding(16.dp)) {
            content()
        }
    }
}

@Composable
private fun ToggleRow(
    title: String,
    subtitle: String,
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit
) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween
    ) {
        Column(Modifier.weight(1f).padding(end = 12.dp)) {
            Text(title, style = MaterialTheme.typography.bodyMedium)
            Spacer(Modifier.height(2.dp))
            Text(
                subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }
        Switch(checked = checked, onCheckedChange = onCheckedChange)
    }
}

private fun uploadFailureReason(error: String?): String {
    val message = error?.trim().orEmpty()
    return when {
        message.isEmpty() -> "Upload failed for an unknown reason."
        message.startsWith("Paused by user", ignoreCase = true) -> "Paused by you."
        message.contains("413") || message.contains("too large", ignoreCase = true) ->
            "HTTP 413: the file is too large for the web server. Increase the reverse-proxy limit (nginx: client_max_body_size)."
        message.contains("no enabled online storage mount", ignoreCase = true) ->
            "The server has no available storage mount. Ask the admin to add or reconnect one."
        message.contains("no storage mount has enough free space", ignoreCase = true) ->
            "The server's storage mounts are full. Ask the admin to free space or add another mount."
        message.contains("storage mount is offline", ignoreCase = true) ->
            "The server's storage drive is offline. Ask the admin to reconnect it."
        message.contains("timeout", ignoreCase = true) ->
            "The upload timed out. Check your connection and try again."
        message.contains("unable to resolve host", ignoreCase = true) ||
            message.contains("failed to connect", ignoreCase = true) ||
            message.contains("network", ignoreCase = true) ->
            "Couldn't reach the server. Check your connection and try again."
        else -> message
    }
}

private fun hasNotificationPermission(context: Context): Boolean {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return true
    return ContextCompat.checkSelfPermission(
        context,
        Manifest.permission.POST_NOTIFICATIONS
    ) == PackageManager.PERMISSION_GRANTED
}
