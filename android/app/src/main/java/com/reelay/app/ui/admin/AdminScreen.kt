package com.reelay.app.ui.admin

import android.graphics.BitmapFactory
import android.util.Base64
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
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
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.Block
import androidx.compose.material.icons.rounded.CheckCircle
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.CloudUpload
import androidx.compose.material.icons.rounded.Delete
import androidx.compose.material.icons.rounded.Devices
import androidx.compose.material.icons.rounded.ErrorOutline
import androidx.compose.material.icons.rounded.MoreVert
import androidx.compose.material.icons.rounded.People
import androidx.compose.material.icons.rounded.PhotoLibrary
import androidx.compose.material.icons.rounded.QrCode2
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material.icons.rounded.SdStorage
import androidx.compose.material.icons.rounded.Storage
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FilterChipDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Tab
import androidx.compose.material3.TabRow
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.reelay.app.core.AdminAuditLogDto
import com.reelay.app.core.AdminDeviceDto
import com.reelay.app.core.AdminMountDto
import com.reelay.app.core.AdminMountJobDto
import com.reelay.app.core.AdminOverviewDto
import com.reelay.app.core.AdminQrResponse
import com.reelay.app.core.AdminUserDto
import com.reelay.app.core.ApiClient
import com.reelay.app.core.ApiException
import com.reelay.app.ui.components.formatBytes
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.text.NumberFormat
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlin.math.roundToLong

private const val BYTES_PER_GB = 1073741824.0

private data class QrState(
    val userId: String,
    val displayName: String,
    val response: AdminQrResponse? = null
)

private data class CreateUserRequest(
    val displayName: String,
    val email: String,
    val role: String,
    val passwordLoginEnabled: Boolean,
    val password: String,
    val quotaBytes: Long?
)

private data class EditUserRequest(
    val displayName: String,
    val email: String,
    val role: String,
    val passwordLoginEnabled: Boolean,
    val newPassword: String?,
    val quotaBytes: Long?,
    val clearQuota: Boolean
)

@Composable
fun AdminScreen(
    apiClient: ApiClient,
    currentUserId: String,
    onBack: () -> Unit
) {
    val scope = rememberCoroutineScope()
    val snackbarHostState = remember { SnackbarHostState() }
    var tabIndex by remember { mutableIntStateOf(0) }
    var overview by remember { mutableStateOf<AdminOverviewDto?>(null) }
    var users by remember { mutableStateOf<List<AdminUserDto>>(emptyList()) }
    var auditLogs by remember { mutableStateOf<List<AdminAuditLogDto>>(emptyList()) }
    var mounts by remember { mutableStateOf<List<AdminMountDto>>(emptyList()) }
    var mountJob by remember { mutableStateOf<AdminMountJobDto?>(null) }
    var loading by remember { mutableStateOf(true) }
    var errorMsg by remember { mutableStateOf<String?>(null) }

    var showCreateUser by remember { mutableStateOf(false) }
    var editUser by remember { mutableStateOf<AdminUserDto?>(null) }
    var qrState by remember { mutableStateOf<QrState?>(null) }
    var devicesDialog by remember { mutableStateOf<Pair<AdminUserDto, List<AdminDeviceDto>>?>(null) }
    var deleteUserConfirm by remember { mutableStateOf<AdminUserDto?>(null) }
    var disableUserConfirm by remember { mutableStateOf<AdminUserDto?>(null) }
    var showAddMount by remember { mutableStateOf(false) }
    var mountToRename by remember { mutableStateOf<AdminMountDto?>(null) }
    var mountToTransfer by remember { mutableStateOf<AdminMountDto?>(null) }
    var mountToRemove by remember { mutableStateOf<AdminMountDto?>(null) }

    var userQuery by remember { mutableStateOf("") }
    var userFilter by remember { mutableStateOf("all") }

    val filteredUsers = remember(users, userQuery, userFilter) {
        val query = userQuery.trim()
        users.filter { user ->
            val matchesFilter = when (userFilter) {
                "admins" -> user.role == "admin"
                "disabled" -> user.status != "active"
                else -> true
            }
            val matchesQuery = query.isEmpty() ||
                user.displayName.contains(query, ignoreCase = true) ||
                user.email.contains(query, ignoreCase = true)
            matchesFilter && matchesQuery
        }
    }
    val hasData = overview != null || users.isNotEmpty() || auditLogs.isNotEmpty() || mounts.isNotEmpty()

    fun showMessage(message: String, long: Boolean = false) {
        scope.launch {
            snackbarHostState.currentSnackbarData?.dismiss()
            snackbarHostState.showSnackbar(
                message = message,
                duration = if (long) SnackbarDuration.Long else SnackbarDuration.Short
            )
        }
    }

    fun refresh() {
        scope.launch {
            loading = true
            errorMsg = null
            runCatching {
                overview = apiClient.adminOverview()
                users = apiClient.adminListUsers().users
                if (tabIndex == 1) {
                    auditLogs = apiClient.adminAuditLogs(limit = 150).logs
                }
                if (tabIndex == 2) {
                    val mountResponse = apiClient.adminListMounts()
                    mounts = mountResponse.mounts
                    if (mountResponse.activeJob != null) {
                        mountJob = mountResponse.activeJob
                    }
                }
            }.onFailure { errorMsg = it.message ?: "Failed to load admin data" }
            loading = false
        }
    }

    fun requestQr(user: AdminUserDto) {
        if (user.status != "active") return
        qrState = QrState(userId = user.id, displayName = user.displayName)
        scope.launch {
            runCatching { apiClient.adminCreateQr(user.id) }
                .onSuccess { response ->
                    val current = qrState
                    if (current != null && current.userId == user.id) {
                        qrState = current.copy(response = response)
                    }
                }
                .onFailure {
                    val current = qrState
                    if (current != null && current.userId == user.id) qrState = null
                    showMessage(it.message ?: "Could not generate QR", long = true)
                }
        }
    }

    fun updateUserStatus(user: AdminUserDto, status: String) {
        scope.launch {
            runCatching { apiClient.adminUpdateUserStatus(user.id, status) }
                .onSuccess {
                    refresh()
                    showMessage(if (status == "active") "User enabled" else "User disabled")
                }
                .onFailure { showMessage(it.message ?: "Could not update user", long = true) }
        }
    }

    fun deleteUser(user: AdminUserDto) {
        scope.launch {
            runCatching { apiClient.adminDeleteUser(user.id) }
                .onSuccess {
                    refresh()
                    showMessage("User deleted")
                }
                .onFailure { showMessage(it.message ?: "Could not delete user", long = true) }
        }
    }

    fun revokeQr() {
        val current = qrState ?: return
        val response = current.response ?: return
        scope.launch {
            runCatching { apiClient.adminRevokeQr(current.userId, response.tokenId) }
                .onSuccess {
                    qrState = null
                    showMessage("QR token revoked")
                }
                .onFailure { showMessage(it.message ?: "Could not revoke QR", long = true) }
        }
    }

    fun addStorageMount(label: String, path: String) {
        showAddMount = false
        scope.launch {
            runCatching { apiClient.adminAddMount(label, path) }
                .onSuccess {
                    refresh()
                    showMessage("Storage mount added")
                }
                .onFailure { showMessage(it.message ?: "Could not add storage mount", long = true) }
        }
    }

    fun renameStorageMount(mount: AdminMountDto, label: String) {
        mountToRename = null
        scope.launch {
            runCatching { apiClient.adminUpdateMount(mount.id, label = label) }
                .onSuccess {
                    refresh()
                    showMessage("Upload target renamed")
                }
                .onFailure { showMessage(it.message ?: "Could not rename mount", long = true) }
        }
    }

    fun setMountEnabled(mount: AdminMountDto, enabled: Boolean) {
        scope.launch {
            runCatching { apiClient.adminUpdateMount(mount.id, enabled = enabled) }
                .onSuccess {
                    refresh()
                    showMessage(if (enabled) "Mount enabled for new uploads" else "Mount disabled for new uploads")
                }
                .onFailure { showMessage(it.message ?: "Could not update mount", long = true) }
        }
    }

    fun beginMountJob(mount: AdminMountDto, remove: Boolean) {
        if (remove) {
            mountToRemove = null
        } else {
            mountToTransfer = null
        }
        scope.launch {
            runCatching {
                if (remove) apiClient.adminRemoveMount(mount.id) else apiClient.adminTransferMount(mount.id)
            }.onSuccess { job ->
                mountJob = job
                refresh()
            }.onFailure {
                showMessage(it.message ?: "Could not start the mount operation", long = true)
            }
        }
    }

    LaunchedEffect(tabIndex) { refresh() }

    LaunchedEffect(mountJob?.id) {
        val trackedId = mountJob?.id ?: return@LaunchedEffect
        while (true) {
            val current = mountJob
            if (current == null || current.id != trackedId || current.state != "running") break
            delay(1000)
            val result = runCatching { apiClient.adminGetMountJob(trackedId) }
            val updated = result.getOrNull()
            if (updated == null) {
                val error = result.exceptionOrNull()
                if (error is ApiException && error.statusCode == 404) {
                    mountJob = current.copy(
                        state = "failed",
                        error = "The mount operation is no longer available on the server."
                    )
                    showMessage("The mount operation is no longer available on the server.", long = true)
                    break
                }
                continue
            }
            mountJob = updated
            if (updated.state != "running") {
                refresh()
                val message = when {
                    updated.state == "completed" && updated.kind == "remove" -> "Mount removed from Reelay"
                    updated.state == "completed" -> "Transfer complete"
                    else -> updated.error.ifBlank { "Mount operation failed" }
                }
                showMessage(message, long = updated.state != "completed")
                break
            }
        }
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(MaterialTheme.colorScheme.background)
            .statusBarsPadding()
            .navigationBarsPadding()
    ) {
        Column(Modifier.fillMaxSize()) {
            Surface(color = MaterialTheme.colorScheme.surface) {
                Column(Modifier.fillMaxWidth()) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(start = 4.dp, end = 12.dp, top = 6.dp, bottom = 6.dp),
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        IconButton(onClick = onBack) {
                            Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "Back")
                        }
                        Column(Modifier.weight(1f)) {
                            Text(
                                "Admin Console",
                                style = MaterialTheme.typography.titleLarge,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis
                            )
                            Text(
                                "Users, storage and QR access",
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis
                            )
                        }
                        when (tabIndex) {
                            0 -> {
                                IconButton(onClick = { refresh() }) {
                                    Icon(Icons.Rounded.Refresh, contentDescription = "Refresh")
                                }
                                FilledTonalButton(
                                    onClick = { showCreateUser = true },
                                    colors = tonalButtonColors(),
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp)
                                ) {
                                    Icon(
                                        Icons.Rounded.Add,
                                        contentDescription = null,
                                        modifier = Modifier.size(18.dp)
                                    )
                                    Spacer(Modifier.width(4.dp))
                                    Text("New user")
                                }
                            }
                            1 -> {
                                OutlinedButton(
                                    onClick = { refresh() },
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp)
                                ) {
                                    Icon(
                                        Icons.Rounded.Refresh,
                                        contentDescription = null,
                                        modifier = Modifier.size(18.dp)
                                    )
                                    Spacer(Modifier.width(4.dp))
                                    Text("Refresh")
                                }
                            }
                            else -> {
                                IconButton(onClick = { refresh() }) {
                                    Icon(Icons.Rounded.Refresh, contentDescription = "Refresh")
                                }
                                FilledTonalButton(
                                    onClick = { showAddMount = true },
                                    colors = tonalButtonColors(),
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp)
                                ) {
                                    Icon(
                                        Icons.Rounded.Add,
                                        contentDescription = null,
                                        modifier = Modifier.size(18.dp)
                                    )
                                    Spacer(Modifier.width(4.dp))
                                    Text("Add mount")
                                }
                            }
                        }
                    }
                    TabRow(selectedTabIndex = tabIndex) {
                        Tab(
                            selected = tabIndex == 0,
                            onClick = { tabIndex = 0 },
                            text = { Text("Users") }
                        )
                        Tab(
                            selected = tabIndex == 1,
                            onClick = { tabIndex = 1 },
                            text = { Text("Audit Log") }
                        )
                        Tab(
                            selected = tabIndex == 2,
                            onClick = { tabIndex = 2 },
                            text = { Text("Mounts") }
                        )
                    }
                }
            }

            if (loading && hasData) {
                LinearProgressIndicator(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(2.dp)
                )
            }
            if (errorMsg != null && hasData) {
                ErrorBanner(message = errorMsg!!, onRetry = { refresh() })
            }

            when {
                loading && !hasData -> {
                    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(strokeWidth = 2.dp)
                    }
                }
                errorMsg != null && !hasData -> {
                    AdminErrorState(message = errorMsg!!, onRetry = { refresh() })
                }
                tabIndex == 0 -> {
                    UsersTabContent(
                        overview = overview,
                        users = users,
                        filteredUsers = filteredUsers,
                        currentUserId = currentUserId,
                        userQuery = userQuery,
                        onUserQueryChange = { userQuery = it },
                        userFilter = userFilter,
                        onUserFilterChange = { userFilter = it },
                        onClearFilters = {
                            userQuery = ""
                            userFilter = "all"
                        },
                        onQr = { requestQr(it) },
                        onEdit = { editUser = it },
                        onDevices = { user ->
                            scope.launch {
                                runCatching { apiClient.adminListDevices(user.id).devices }
                                    .onSuccess { devicesDialog = user to it }
                                    .onFailure { showMessage(it.message ?: "Could not load devices", long = true) }
                            }
                        },
                        onToggleStatus = { user ->
                            if (user.status == "active") {
                                disableUserConfirm = user
                            } else {
                                updateUserStatus(user, "active")
                            }
                        },
                        onDelete = { deleteUserConfirm = it }
                    )
                }
                tabIndex == 1 -> {
                    AuditTabContent(logs = auditLogs, loading = loading)
                }
                else -> {
                    MountsTabContent(
                        mounts = mounts,
                        loading = loading,
                        job = mountJob,
                        onDismissJob = { mountJob = null },
                        onAddMount = { showAddMount = true },
                        onRename = { mountToRename = it },
                        onToggleEnabled = { mount -> setMountEnabled(mount, !mount.enabled) },
                        onTransfer = { mountToTransfer = it },
                        onRemove = { mountToRemove = it }
                    )
                }
            }
        }

        SnackbarHost(
            hostState = snackbarHostState,
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .padding(12.dp)
        )
    }

    if (showCreateUser) {
        CreateUserDialog(
            onDismiss = { showCreateUser = false },
            onCreate = { request ->
                showCreateUser = false
                scope.launch {
                    runCatching {
                        apiClient.adminCreateUser(
                            displayName = request.displayName,
                            email = request.email,
                            role = request.role,
                            passwordLoginEnabled = request.passwordLoginEnabled,
                            password = request.password,
                            storageQuotaBytes = request.quotaBytes
                        )
                    }.onSuccess { created ->
                        refresh()
                        requestQr(created)
                    }.onFailure {
                        showMessage(it.message ?: "Could not create user", long = true)
                    }
                }
            }
        )
    }

    editUser?.let { user ->
        EditUserDialog(
            user = user,
            onDismiss = { editUser = null },
            onSave = { request ->
                val target = user
                editUser = null
                scope.launch {
                    runCatching {
                        apiClient.adminUpdateUser(
                            userId = target.id,
                            displayName = request.displayName,
                            email = request.email,
                            role = request.role,
                            passwordLoginEnabled = request.passwordLoginEnabled,
                            newPassword = request.newPassword,
                            storageQuotaBytes = request.quotaBytes,
                            clearQuota = request.clearQuota
                        )
                    }.onSuccess {
                        refresh()
                        showMessage("User updated")
                    }.onFailure {
                        showMessage(it.message ?: "Could not update user", long = true)
                    }
                }
            }
        )
    }

    qrState?.let { state ->
        QrDialog(
            state = state,
            onDismiss = { qrState = null },
            onRevoke = { revokeQr() }
        )
    }

    devicesDialog?.let { (user, devices) ->
        AlertDialog(
            onDismissRequest = { devicesDialog = null },
            title = { Text("Devices for ${user.displayName}") },
            text = {
                Column(
                    modifier = Modifier.verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    if (devices.isEmpty()) {
                        Text(
                            "No paired devices yet.",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    } else {
                        devices.forEach { d ->
                            Row(
                                Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Column(Modifier.weight(1f)) {
                                    Text(d.deviceName, style = MaterialTheme.typography.bodyMedium)
                                    Text(
                                        if (d.revokedAt != null) {
                                            "Revoked ${formatDateTime(d.revokedAt)}"
                                        } else {
                                            "Last seen ${formatDateTime(d.lastSeenAt)}"
                                        },
                                        style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                    if (d.appVersion.isNotBlank()) {
                                        Text(
                                            "App ${d.appVersion}",
                                            style = MaterialTheme.typography.bodySmall,
                                            color = MaterialTheme.colorScheme.onSurfaceVariant
                                        )
                                    }
                                }
                                if (d.revokedAt == null) {
                                    TextButton(onClick = {
                                        scope.launch {
                                            runCatching {
                                                apiClient.adminRevokeDevice(user.id, d.id)
                                            }.onSuccess {
                                                runCatching {
                                                    apiClient.adminListDevices(user.id).devices
                                                }.onSuccess {
                                                    devicesDialog = user to it
                                                    refresh()
                                                }
                                            }.onFailure {
                                                showMessage(it.message ?: "Could not revoke device", long = true)
                                            }
                                        }
                                    }) {
                                        Text("Revoke", color = MaterialTheme.colorScheme.error)
                                    }
                                }
                            }
                            HorizontalDivider(color = MaterialTheme.colorScheme.outline.copy(alpha = 0.4f))
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(onClick = { devicesDialog = null }) { Text("Close") }
            }
        )
    }

    deleteUserConfirm?.let { user ->
        AlertDialog(
            onDismissRequest = { deleteUserConfirm = null },
            title = { Text("Delete ${user.displayName}?") },
            text = {
                Text(
                    "This permanently deletes the account and ALL backed-up photos and videos owned by this user. This cannot be undone."
                )
            },
            confirmButton = {
                TextButton(onClick = {
                    val target = user
                    deleteUserConfirm = null
                    deleteUser(target)
                }) {
                    Text("Delete user", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { deleteUserConfirm = null }) { Text("Cancel") }
            }
        )
    }

    disableUserConfirm?.let { user ->
        AlertDialog(
            onDismissRequest = { disableUserConfirm = null },
            title = { Text("Disable ${user.displayName}?") },
            text = {
                Text(
                    "Disabling the account signs out all active devices and invalidates unused login QR codes. The account and its media are kept."
                )
            },
            confirmButton = {
                TextButton(onClick = {
                    val target = user
                    disableUserConfirm = null
                    updateUserStatus(target, "disabled")
                }) {
                    Text("Disable user", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { disableUserConfirm = null }) { Text("Cancel") }
            }
        )
    }

    if (showAddMount) {
        AddMountDialog(
            onDismiss = { showAddMount = false },
            onAdd = { label, path -> addStorageMount(label, path) }
        )
    }

    mountToRename?.let { mount ->
        RenameMountDialog(
            mount = mount,
            onDismiss = { mountToRename = null },
            onRename = { label -> renameStorageMount(mount, label) }
        )
    }

    mountToTransfer?.let { mount ->
        MountActionDialog(
            mount = mount,
            remove = false,
            onDismiss = { mountToTransfer = null },
            onConfirm = { beginMountJob(mount, remove = false) }
        )
    }

    mountToRemove?.let { mount ->
        MountActionDialog(
            mount = mount,
            remove = true,
            onDismiss = { mountToRemove = null },
            onConfirm = { beginMountJob(mount, remove = true) }
        )
    }
}

@Composable
private fun UsersTabContent(
    overview: AdminOverviewDto?,
    users: List<AdminUserDto>,
    filteredUsers: List<AdminUserDto>,
    currentUserId: String,
    userQuery: String,
    onUserQueryChange: (String) -> Unit,
    userFilter: String,
    onUserFilterChange: (String) -> Unit,
    onClearFilters: () -> Unit,
    onQr: (AdminUserDto) -> Unit,
    onEdit: (AdminUserDto) -> Unit,
    onDevices: (AdminUserDto) -> Unit,
    onToggleStatus: (AdminUserDto) -> Unit,
    onDelete: (AdminUserDto) -> Unit
) {
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        if (overview != null) {
            item(key = "overview") {
                DashboardOverview(overview = overview, users = users)
            }
        }
        item(key = "users-header") {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("Users", style = MaterialTheme.typography.titleLarge, modifier = Modifier.weight(1f))
                val isFiltered = userQuery.isNotBlank() || userFilter != "all"
                Text(
                    if (isFiltered) {
                        "${filteredUsers.size} of ${users.size} user${if (users.size == 1) "" else "s"}"
                    } else {
                        "${users.size} user${if (users.size == 1) "" else "s"}"
                    },
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        }
        item(key = "search") {
            OutlinedTextField(
                value = userQuery,
                onValueChange = onUserQueryChange,
                singleLine = true,
                shape = RoundedCornerShape(16.dp),
                placeholder = { Text("Search name or email") },
                leadingIcon = { Icon(Icons.Rounded.Search, contentDescription = null) },
                trailingIcon = if (userQuery.isNotEmpty()) {
                    {
                        IconButton(onClick = { onUserQueryChange("") }) {
                            Icon(Icons.Rounded.Close, contentDescription = "Clear search")
                        }
                    }
                } else {
                    null
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
        item(key = "filters") {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                AdminFilterChip(
                    selected = userFilter == "all",
                    onClick = { onUserFilterChange("all") },
                    label = "All"
                )
                AdminFilterChip(
                    selected = userFilter == "admins",
                    onClick = { onUserFilterChange("admins") },
                    label = "Admins"
                )
                AdminFilterChip(
                    selected = userFilter == "disabled",
                    onClick = { onUserFilterChange("disabled") },
                    label = "Disabled"
                )
            }
        }

        if (filteredUsers.isEmpty()) {
            item(key = "empty-users") {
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
                        Icon(
                            Icons.Rounded.People,
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(34.dp)
                        )
                        Spacer(Modifier.height(8.dp))
                        Text(
                            if (users.isEmpty()) "No users yet" else "No matching users",
                            style = MaterialTheme.typography.titleMedium
                        )
                        Spacer(Modifier.height(4.dp))
                        Text(
                            if (users.isEmpty()) {
                                "Create the first account with the New user button."
                            } else {
                                "Try a different search or filter."
                            },
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                        if (users.isNotEmpty()) {
                            TextButton(onClick = onClearFilters) {
                                Text("Clear search and filters")
                            }
                        }
                    }
                }
            }
        } else {
            items(filteredUsers, key = { it.id }) { user ->
                UserCard(
                    user = user,
                    isSelf = user.id == currentUserId,
                    onQr = { onQr(user) },
                    onEdit = { onEdit(user) },
                    onDevices = { onDevices(user) },
                    onToggleStatus = { onToggleStatus(user) },
                    onDelete = { onDelete(user) }
                )
            }
        }
    }
}

@Composable
private fun DashboardOverview(
    overview: AdminOverviewDto,
    users: List<AdminUserDto>
) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Text("Overview", style = MaterialTheme.typography.titleLarge)
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            StatCard(
                icon = Icons.Rounded.People,
                label = "Users",
                value = formatCount(overview.usersActive),
                subtitle = "${formatCount(overview.usersTotal)} total accounts",
                modifier = Modifier.weight(1f)
            )
            StatCard(
                icon = Icons.Rounded.PhotoLibrary,
                label = "Media",
                value = formatCount(overview.mediaTotal),
                subtitle = "${formatCount(overview.mediaTrashed)} in Trash",
                modifier = Modifier.weight(1f)
            )
        }
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            StatCard(
                icon = Icons.Rounded.Storage,
                label = "Library",
                value = formatBytes(overview.storageUsed),
                subtitle = "media storage",
                modifier = Modifier.weight(1f)
            )
            StatCard(
                icon = Icons.Rounded.SdStorage,
                label = "Disk free",
                value = formatBytes(overview.disk.availBytes),
                subtitle = "of ${formatBytes(overview.disk.totalBytes)}",
                modifier = Modifier.weight(1f)
            )
        }
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            StatCard(
                icon = Icons.Rounded.CloudUpload,
                label = "Uploads",
                value = formatCount(overview.activeUploads),
                subtitle = "in progress",
                modifier = Modifier.weight(1f)
            )
            StatCard(
                icon = Icons.Rounded.Devices,
                label = "Devices",
                value = formatCount(overview.activeDevices),
                subtitle = "paired",
                modifier = Modifier.weight(1f)
            )
        }
        StorageOverviewCard(overview = overview, users = users)
    }
}

@Composable
private fun StatCard(
    icon: ImageVector,
    label: String,
    value: String,
    subtitle: String,
    modifier: Modifier = Modifier
) {
    Surface(
        modifier = modifier.height(116.dp),
        shape = RoundedCornerShape(18.dp),
        color = MaterialTheme.colorScheme.surface,
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.45f))
    ) {
        Column(Modifier.padding(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box(
                    modifier = Modifier
                        .size(30.dp)
                        .background(MaterialTheme.colorScheme.primary.copy(alpha = 0.12f), CircleShape),
                    contentAlignment = Alignment.Center
                ) {
                    Icon(
                        imageVector = icon,
                        contentDescription = null,
                        tint = MaterialTheme.colorScheme.primary,
                        modifier = Modifier.size(17.dp)
                    )
                }
                Spacer(Modifier.width(8.dp))
                Text(
                    text = label,
                    style = MaterialTheme.typography.labelMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1
                )
            }
            Spacer(Modifier.height(9.dp))
            Text(
                text = value,
                style = MaterialTheme.typography.headlineSmall,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
            Spacer(Modifier.height(2.dp))
            Text(
                text = subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
        }
    }
}

@Composable
private fun StorageOverviewCard(
    overview: AdminOverviewDto,
    users: List<AdminUserDto>
) {
    val total = overview.disk.totalBytes
    val available = overview.disk.availBytes
    val used = (total - available).coerceAtLeast(0L)
    val usedFraction = if (total > 0L) {
        (used.toFloat() / total.toFloat()).coerceIn(0f, 1f)
    } else {
        0f
    }
    val topUsers = remember(users) {
        users.filter { it.storageUsedBytes > 0L }
            .sortedByDescending { it.storageUsedBytes }
            .take(5)
    }
    val maxUsed = topUsers.firstOrNull()?.storageUsedBytes?.coerceAtLeast(1L) ?: 1L

    Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(18.dp),
        color = MaterialTheme.colorScheme.surface,
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.45f))
    ) {
        Column(Modifier.fillMaxWidth().padding(16.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(
                    Icons.Rounded.Storage,
                    contentDescription = null,
                    tint = MaterialTheme.colorScheme.primary,
                    modifier = Modifier.size(18.dp)
                )
                Spacer(Modifier.width(8.dp))
                Text(
                    "Storage usage",
                    style = MaterialTheme.typography.titleMedium,
                    modifier = Modifier.weight(1f)
                )
                Text(
                    "${formatBytes(used)} / ${formatBytes(total)}",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
            Spacer(Modifier.height(10.dp))
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(8.dp)
                    .clip(RoundedCornerShape(4.dp))
                    .background(MaterialTheme.colorScheme.surfaceVariant)
            ) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(usedFraction)
                        .height(8.dp)
                        .background(MaterialTheme.colorScheme.primary, RoundedCornerShape(4.dp))
                )
            }
            Spacer(Modifier.height(4.dp))
            Text(
                "${formatPercent(usedFraction)} of disk used · ${formatBytes(available)} available",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )

            Spacer(Modifier.height(14.dp))
            Text(
                "Top storage users",
                style = MaterialTheme.typography.labelMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            Spacer(Modifier.height(8.dp))
            if (topUsers.isEmpty()) {
                Text(
                    "No media stored yet.",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            } else {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    topUsers.forEach { user ->
                        Column {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(
                                    user.displayName,
                                    style = MaterialTheme.typography.bodyMedium,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f)
                                )
                                Text(
                                    formatBytes(user.storageUsedBytes),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                            Spacer(Modifier.height(4.dp))
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .height(6.dp)
                                    .clip(RoundedCornerShape(3.dp))
                                    .background(MaterialTheme.colorScheme.surfaceVariant)
                            ) {
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth(
                                            (user.storageUsedBytes.toFloat() / maxUsed.toFloat())
                                                .coerceIn(0f, 1f)
                                        )
                                        .height(6.dp)
                                        .background(
                                            MaterialTheme.colorScheme.primary,
                                            RoundedCornerShape(3.dp)
                                        )
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun UserCard(
    user: AdminUserDto,
    isSelf: Boolean,
    onQr: () -> Unit,
    onEdit: () -> Unit,
    onDevices: () -> Unit,
    onToggleStatus: () -> Unit,
    onDelete: () -> Unit
) {
    var menuOpen by remember { mutableStateOf(false) }
    val active = user.status == "active"
    val quota = user.storageQuotaBytes
    val primary = MaterialTheme.colorScheme.primary
    val surfaceVariant = MaterialTheme.colorScheme.surfaceVariant
    val onSurfaceVariant = MaterialTheme.colorScheme.onSurfaceVariant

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
                    Text(
                        initials(user.displayName),
                        style = MaterialTheme.typography.titleMedium,
                        color = primary
                    )
                }
                Spacer(Modifier.width(12.dp))
                Column(Modifier.weight(1f)) {
                    Text(
                        user.displayName,
                        style = MaterialTheme.typography.titleMedium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                    if (user.email.isNotBlank()) {
                        Text(
                            user.email,
                            style = MaterialTheme.typography.bodySmall,
                            color = onSurfaceVariant,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }
                Pill(
                    text = if (active) "Active" else "Disabled",
                    background = if (active) {
                        primary.copy(alpha = 0.12f)
                    } else {
                        MaterialTheme.colorScheme.error.copy(alpha = 0.12f)
                    },
                    content = if (active) primary else MaterialTheme.colorScheme.error
                )
            }

            Spacer(Modifier.height(10.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Pill(
                    text = if (user.role == "admin") "Admin" else "User",
                    background = if (user.role == "admin") primary.copy(alpha = 0.12f) else surfaceVariant,
                    content = if (user.role == "admin") primary else onSurfaceVariant
                )
                Pill(
                    text = if (user.passwordLoginEnabled) "Password" else "QR only",
                    background = surfaceVariant,
                    content = onSurfaceVariant
                )
                Pill(
                    text = "${user.activeDeviceCount} device${if (user.activeDeviceCount == 1L) "" else "s"}",
                    background = surfaceVariant,
                    content = onSurfaceVariant
                )
            }

            Spacer(Modifier.height(12.dp))
            if (quota != null) {
                val fraction = if (quota > 0L) {
                    (user.storageUsedBytes.toFloat() / quota.toFloat()).coerceIn(0f, 1f)
                } else {
                    0f
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        "Storage",
                        style = MaterialTheme.typography.bodySmall,
                        color = onSurfaceVariant,
                        modifier = Modifier.weight(1f)
                    )
                    Text(
                        "${formatBytes(user.storageUsedBytes)} / ${formatBytes(quota)}",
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
                            .fillMaxWidth(fraction)
                            .height(6.dp)
                            .background(
                                if (fraction >= 0.9f) MaterialTheme.colorScheme.error else primary,
                                RoundedCornerShape(3.dp)
                            )
                    )
                }
            } else {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        "Storage",
                        style = MaterialTheme.typography.bodySmall,
                        color = onSurfaceVariant,
                        modifier = Modifier.weight(1f)
                    )
                    Text(
                        "${formatBytes(user.storageUsedBytes)} used",
                        style = MaterialTheme.typography.bodySmall,
                        color = onSurfaceVariant
                    )
                }
            }

            Spacer(Modifier.height(6.dp))
            val meta = buildList {
                if (user.createdAt.isNotBlank()) add("Joined ${formatDate(user.createdAt)}")
                add("${formatCount(user.mediaCount)} media item${if (user.mediaCount == 1L) "" else "s"}")
            }.joinToString(" · ")
            Text(meta, style = MaterialTheme.typography.bodySmall, color = onSurfaceVariant)

            Spacer(Modifier.height(8.dp))
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(2.dp)
            ) {
                if (active) {
                    FilledTonalButton(
                        onClick = onQr,
                        colors = tonalButtonColors(),
                        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp)
                    ) {
                        Icon(
                            Icons.Rounded.QrCode2,
                            contentDescription = null,
                            modifier = Modifier.size(16.dp)
                        )
                        Spacer(Modifier.width(4.dp))
                        Text("QR")
                    }
                }
                TextButton(
                    onClick = onEdit,
                    contentPadding = PaddingValues(horizontal = 8.dp)
                ) { Text("Edit") }
                TextButton(
                    onClick = onDevices,
                    contentPadding = PaddingValues(horizontal = 8.dp)
                ) { Text("Devices") }
                Spacer(Modifier.weight(1f))
                Box {
                    IconButton(onClick = { menuOpen = true }) {
                        Icon(
                            Icons.Rounded.MoreVert,
                            contentDescription = "More user actions"
                        )
                    }
                    DropdownMenu(
                        expanded = menuOpen,
                        onDismissRequest = { menuOpen = false }
                    ) {
                        DropdownMenuItem(
                            text = { Text(if (active) "Disable user" else "Enable user") },
                            leadingIcon = {
                                Icon(
                                    if (active) Icons.Rounded.Block else Icons.Rounded.CheckCircle,
                                    contentDescription = null
                                )
                            },
                            onClick = {
                                menuOpen = false
                                onToggleStatus()
                            }
                        )
                        if (!isSelf) {
                            DropdownMenuItem(
                                text = { Text("Delete user") },
                                leadingIcon = {
                                    Icon(
                                        Icons.Rounded.Delete,
                                        contentDescription = null,
                                        tint = MaterialTheme.colorScheme.error
                                    )
                                },
                                onClick = {
                                    menuOpen = false
                                    onDelete()
                                }
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun Pill(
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
private fun CreateUserDialog(
    onDismiss: () -> Unit,
    onCreate: (CreateUserRequest) -> Unit
) {
    var name by remember { mutableStateOf("") }
    var email by remember { mutableStateOf("") }
    var role by remember { mutableStateOf("user") }
    var passwordLoginEnabled by remember { mutableStateOf(false) }
    var password by remember { mutableStateOf("") }
    var quotaText by remember { mutableStateOf("") }

    val quotaValid = quotaText.isBlank() || parseQuotaGb(quotaText) != null
    val canCreate = name.isNotBlank() && quotaValid &&
        (!passwordLoginEnabled || (email.isNotBlank() && password.length >= 10))

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Create user") },
        text = {
            Column(
                modifier = Modifier.verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                OutlinedTextField(
                    value = name,
                    onValueChange = { name = it },
                    label = { Text("Display name") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                OutlinedTextField(
                    value = email,
                    onValueChange = { email = it },
                    label = { Text("Email") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                Text(
                    "Role",
                    style = MaterialTheme.typography.labelMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    AdminFilterChip(
                        selected = role == "user",
                        onClick = { role = "user" },
                        label = "User"
                    )
                    AdminFilterChip(
                        selected = role == "admin",
                        onClick = { role = "admin" },
                        label = "Admin"
                    )
                }
                OutlinedTextField(
                    value = quotaText,
                    onValueChange = { quotaText = it },
                    label = { Text("Storage quota (GB)") },
                    placeholder = { Text("Unlimited") },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    supportingText = { Text("Leave blank for unlimited") },
                    modifier = Modifier.fillMaxWidth()
                )
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text("Password fallback", style = MaterialTheme.typography.bodyMedium)
                    Switch(
                        checked = passwordLoginEnabled,
                        onCheckedChange = { passwordLoginEnabled = it }
                    )
                }
                if (passwordLoginEnabled) {
                    OutlinedTextField(
                        value = password,
                        onValueChange = { password = it },
                        label = { Text("Password (min 10 chars)") },
                        visualTransformation = PasswordVisualTransformation(),
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                }
                Text(
                    "A one-time login QR will be generated after the account is created.",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        },
        confirmButton = {
            TextButton(
                enabled = canCreate,
                onClick = {
                    onCreate(
                        CreateUserRequest(
                            displayName = name,
                            email = email,
                            role = role,
                            passwordLoginEnabled = passwordLoginEnabled,
                            password = if (passwordLoginEnabled) password else "",
                            quotaBytes = parseQuotaGb(quotaText)
                        )
                    )
                }
            ) { Text("Create") }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("Cancel") }
        }
    )
}

@Composable
private fun EditUserDialog(
    user: AdminUserDto,
    onDismiss: () -> Unit,
    onSave: (EditUserRequest) -> Unit
) {
    var name by remember(user.id) { mutableStateOf(user.displayName) }
    var email by remember(user.id) { mutableStateOf(user.email) }
    var role by remember(user.id) { mutableStateOf(user.role) }
    var passwordLoginEnabled by remember(user.id) { mutableStateOf(user.passwordLoginEnabled) }
    var newPassword by remember(user.id) { mutableStateOf("") }
    var quotaText by remember(user.id) {
        mutableStateOf(user.storageQuotaBytes?.let { formatQuotaGb(it) } ?: "")
    }

    val quotaValid = quotaText.isBlank() || parseQuotaGb(quotaText) != null
    val passwordValid = when {
        !passwordLoginEnabled -> true
        email.isBlank() -> false
        !user.passwordLoginEnabled -> newPassword.length >= 10
        newPassword.isNotEmpty() -> newPassword.length >= 10
        else -> true
    }
    val canSave = name.isNotBlank() && quotaValid && passwordValid

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Edit ${user.displayName}") },
        text = {
            Column(
                modifier = Modifier.verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                OutlinedTextField(
                    value = name,
                    onValueChange = { name = it },
                    label = { Text("Display name") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                OutlinedTextField(
                    value = email,
                    onValueChange = { email = it },
                    label = { Text("Email") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                Text(
                    "Role",
                    style = MaterialTheme.typography.labelMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    AdminFilterChip(
                        selected = role == "user",
                        onClick = { role = "user" },
                        label = "User"
                    )
                    AdminFilterChip(
                        selected = role == "admin",
                        onClick = { role = "admin" },
                        label = "Admin"
                    )
                }
                OutlinedTextField(
                    value = quotaText,
                    onValueChange = { quotaText = it },
                    label = { Text("Storage quota (GB)") },
                    placeholder = { Text("Unlimited") },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    supportingText = { Text("Leave blank for unlimited") },
                    modifier = Modifier.fillMaxWidth()
                )
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text("Password fallback", style = MaterialTheme.typography.bodyMedium)
                    Switch(
                        checked = passwordLoginEnabled,
                        onCheckedChange = { passwordLoginEnabled = it }
                    )
                }
                if (passwordLoginEnabled) {
                    OutlinedTextField(
                        value = newPassword,
                        onValueChange = { newPassword = it },
                        label = {
                            Text(if (user.passwordLoginEnabled) "New password (optional)" else "Password")
                        },
                        supportingText = {
                            Text(
                                if (user.passwordLoginEnabled) {
                                    "Leave blank to keep the current password."
                                } else {
                                    "Required when enabling password login for a QR-only account."
                                }
                            )
                        },
                        visualTransformation = PasswordVisualTransformation(),
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                }
            }
        },
        confirmButton = {
            TextButton(
                enabled = canSave,
                onClick = {
                    onSave(
                        EditUserRequest(
                            displayName = name,
                            email = email,
                            role = role,
                            passwordLoginEnabled = passwordLoginEnabled,
                            newPassword = if (passwordLoginEnabled && newPassword.isNotEmpty()) {
                                newPassword
                            } else {
                                null
                            },
                            quotaBytes = parseQuotaGb(quotaText),
                            clearQuota = quotaText.isBlank()
                        )
                    )
                }
            ) { Text("Save") }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("Cancel") }
        }
    )
}

@Composable
private fun QrDialog(
    state: QrState,
    onDismiss: () -> Unit,
    onRevoke: () -> Unit
) {
    val response = state.response
    val bitmap = remember(response?.qrPngBase64) {
        response?.let { qr ->
            runCatching {
                val bytes = Base64.decode(qr.qrPngBase64, Base64.DEFAULT)
                BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap()
            }.getOrNull()
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Login QR for ${state.displayName}") },
        text = {
            Column(
                modifier = Modifier.fillMaxWidth(),
                horizontalAlignment = Alignment.CenterHorizontally
            ) {
                if (response == null) {
                    CircularProgressIndicator(strokeWidth = 2.dp)
                    Spacer(Modifier.height(12.dp))
                    Text(
                        "Generating a secure one-time code…",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                } else {
                    Text(
                        "Single-use onboarding code. Expires ${formatDateTime(response.expiresAt)}.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                    Spacer(Modifier.height(14.dp))
                    if (bitmap != null) {
                        Box(
                            modifier = Modifier
                                .background(Color.White, RoundedCornerShape(14.dp))
                                .padding(12.dp)
                        ) {
                            Image(
                                bitmap = bitmap,
                                contentDescription = "One-time QR code",
                                modifier = Modifier.size(220.dp)
                            )
                        }
                    } else {
                        Text(
                            "Could not decode the QR image.",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.error
                        )
                    }
                    Spacer(Modifier.height(8.dp))
                    Text(
                        response.serverUrl,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                }
            }
        },
        confirmButton = {
            Row {
                if (response != null) {
                    TextButton(onClick = onRevoke) {
                        Text("Revoke token", color = MaterialTheme.colorScheme.error)
                    }
                }
                TextButton(onClick = onDismiss) { Text("Done") }
            }
        }
    )
}

@Composable
private fun AuditTabContent(
    logs: List<AdminAuditLogDto>,
    loading: Boolean
) {
    when {
        loading && logs.isEmpty() -> {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator(strokeWidth = 2.dp)
            }
        }
        logs.isEmpty() -> {
            Box(Modifier.fillMaxSize().padding(24.dp), contentAlignment = Alignment.Center) {
                Column(horizontalAlignment = Alignment.CenterHorizontally) {
                    Icon(
                        Icons.Rounded.ErrorOutline,
                        contentDescription = null,
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(34.dp)
                    )
                    Spacer(Modifier.height(8.dp))
                    Text("No audit events yet", style = MaterialTheme.typography.titleMedium)
                    Spacer(Modifier.height(4.dp))
                    Text(
                        "Account, device and media actions will appear here.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
            }
        }
        else -> {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(16.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                items(logs, key = { it.id }) { log ->
                    Surface(
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(14.dp),
                        color = MaterialTheme.colorScheme.surface,
                        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.45f))
                    ) {
                        Column(Modifier.fillMaxWidth().padding(12.dp)) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(
                                    friendlyAction(log.action),
                                    style = MaterialTheme.typography.titleMedium,
                                    modifier = Modifier.weight(1f)
                                )
                                Text(
                                    formatDateTime(log.createdAt),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                            Spacer(Modifier.height(4.dp))
                            val target = buildString {
                                append(log.targetType)
                                if (log.targetId.isNotBlank()) append(" ")
                                if (log.targetId.isNotBlank()) append(log.targetId.take(8))
                            }
                            Text(
                                "${log.actorName.ifBlank { "system" }} · $target · ${log.ipAddress.ifBlank { "—" }}",
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ErrorBanner(
    message: String,
    onRetry: () -> Unit
) {
    Surface(
        color = MaterialTheme.colorScheme.errorContainer,
        shape = RoundedCornerShape(14.dp),
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 8.dp)
    ) {
        Row(
            modifier = Modifier.padding(12.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Icon(
                Icons.Rounded.ErrorOutline,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.onErrorContainer
            )
            Spacer(Modifier.width(8.dp))
            Text(
                message,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onErrorContainer,
                modifier = Modifier.weight(1f)
            )
            TextButton(onClick = onRetry) {
                Text("Retry", color = MaterialTheme.colorScheme.onErrorContainer)
            }
        }
    }
}

@Composable
private fun AdminErrorState(
    message: String,
    onRetry: () -> Unit
) {
    Box(
        modifier = Modifier
            .fillMaxSize()
            .padding(24.dp),
        contentAlignment = Alignment.Center
    ) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            Icon(
                Icons.Rounded.ErrorOutline,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.error,
                modifier = Modifier.size(40.dp)
            )
            Spacer(Modifier.height(10.dp))
            Text("Unable to load admin data", style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(4.dp))
            Text(
                message,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            Spacer(Modifier.height(12.dp))
            FilledTonalButton(
                onClick = onRetry,
                colors = tonalButtonColors()
            ) { Text("Try again") }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AdminFilterChip(
    selected: Boolean,
    onClick: () -> Unit,
    label: String
) {
    FilterChip(
        selected = selected,
        onClick = onClick,
        label = { Text(label) },
        colors = FilterChipDefaults.filterChipColors(
            selectedContainerColor = MaterialTheme.colorScheme.primaryContainer,
            selectedLabelColor = MaterialTheme.colorScheme.onPrimaryContainer
        )
    )
}

@Composable
private fun tonalButtonColors() = ButtonDefaults.filledTonalButtonColors(
    containerColor = MaterialTheme.colorScheme.primaryContainer,
    contentColor = MaterialTheme.colorScheme.onPrimaryContainer
)

private fun formatCount(value: Long): String = NumberFormat.getIntegerInstance().format(value)

private fun formatPercent(fraction: Float): String =
    String.format(Locale.US, "%.0f%%", fraction * 100f)

private fun formatDate(iso: String): String {
    if (iso.isBlank()) return "—"
    return runCatching {
        DateTimeFormatter.ofPattern("MMM d, yyyy", Locale.getDefault())
            .withZone(ZoneId.systemDefault())
            .format(Instant.parse(iso))
    }.getOrElse { iso.take(10) }
}

private fun formatDateTime(iso: String): String {
    if (iso.isBlank()) return "—"
    return runCatching {
        DateTimeFormatter.ofPattern("MMM d, yyyy, h:mm a", Locale.getDefault())
            .withZone(ZoneId.systemDefault())
            .format(Instant.parse(iso))
    }.getOrElse { iso }
}

private fun friendlyAction(action: String): String =
    action.replace('_', ' ').replaceFirstChar { it.uppercase() }

private fun initials(displayName: String): String {
    val parts = displayName.trim().split(Regex("\\s+")).filter { it.isNotBlank() }
    if (parts.isEmpty()) return "?"
    return parts.take(2).joinToString("") { it.first().uppercaseChar().toString() }
}

private fun parseQuotaGb(text: String): Long? {
    val trimmed = text.trim().replace(',', '.')
    if (trimmed.isEmpty()) return null
    val gb = trimmed.toDoubleOrNull() ?: return null
    if (!gb.isFinite() || gb < 0.0) return null
    return (gb * BYTES_PER_GB).roundToLong()
}

private fun formatQuotaGb(bytes: Long): String {
    val gb = bytes.toDouble() / BYTES_PER_GB
    return if (gb == gb.toLong().toDouble()) {
        gb.toLong().toString()
    } else {
        String.format(Locale.US, "%.2f", gb).trimEnd('0').trimEnd('.')
    }
}
