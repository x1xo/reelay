package com.reelay.app

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.DeleteOutline
import androidx.compose.material.icons.rounded.PhotoLibrary
import androidx.compose.material.icons.rounded.PhotoAlbum
import androidx.compose.material.icons.rounded.Settings
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import com.reelay.app.sync.SyncScheduler
import com.reelay.app.ui.admin.AdminScreen
import com.reelay.app.ui.albums.AlbumsScreen
import com.reelay.app.ui.gallery.GalleryScreen
import com.reelay.app.ui.onboarding.LoginScreen
import com.reelay.app.ui.settings.SettingsScreen
import com.reelay.app.ui.theme.ReelayTheme
import com.reelay.app.ui.trash.TrashScreen

private enum class AppTab(val label: String) {
    GALLERY("Gallery"),
    ALBUMS("Albums"),
    TRASH("Trash"),
    SETTINGS("Settings")
}

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val app = application as ReelayApp
        setContent {
            ReelayTheme {
                ReelayRoot(app)
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ReelayRoot(app: ReelayApp) {
    val context = LocalContext.current
    val session by app.secureStore.sessionFlow.collectAsState()
    var currentTab by remember { mutableStateOf(AppTab.GALLERY) }
    var showAdmin by remember { mutableStateOf(false) }

    if (session == null) {
        LoginScreen(
            apiClient = app.apiClient,
            onAuthenticated = {
                SyncScheduler.configureAll(context, app.secureStore.currentSettings())
                currentTab = AppTab.GALLERY
                showAdmin = false
            }
        )
        return
    }

    if (showAdmin && session?.role == "admin") {
        AdminScreen(
            apiClient = app.apiClient,
            currentUserId = session?.userId.orEmpty(),
            onBack = { showAdmin = false }
        )
        return
    }

    Scaffold(
        containerColor = MaterialTheme.colorScheme.background,
        topBar = {
            TopAppBar(
                title = {
                    Text(
                        text = if (currentTab == AppTab.GALLERY) "Reelay" else currentTab.label,
                        style = MaterialTheme.typography.titleLarge
                    )
                },
                colors = TopAppBarDefaults.topAppBarColors(
                    containerColor = MaterialTheme.colorScheme.background
                ),
                actions = {
                    if (currentTab != AppTab.SETTINGS) {
                        IconButton(onClick = { currentTab = AppTab.SETTINGS }) {
                            Icon(Icons.Rounded.Settings, contentDescription = "Settings")
                        }
                    }
                }
            )
        },
        bottomBar = {
            NavigationBar(containerColor = MaterialTheme.colorScheme.surface) {
                NavigationBarItem(
                    selected = currentTab == AppTab.GALLERY,
                    onClick = { currentTab = AppTab.GALLERY },
                    icon = { Icon(Icons.Rounded.PhotoLibrary, contentDescription = null) },
                    label = { Text(AppTab.GALLERY.label) }
                )
                NavigationBarItem(
                    selected = currentTab == AppTab.ALBUMS,
                    onClick = { currentTab = AppTab.ALBUMS },
                    icon = { Icon(Icons.Rounded.PhotoAlbum, contentDescription = null) },
                    label = { Text(AppTab.ALBUMS.label) }
                )
                NavigationBarItem(
                    selected = currentTab == AppTab.TRASH,
                    onClick = { currentTab = AppTab.TRASH },
                    icon = { Icon(Icons.Rounded.DeleteOutline, contentDescription = null) },
                    label = { Text(AppTab.TRASH.label) }
                )
            }
        }
    ) { innerPadding ->
        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(innerPadding)
        ) {
            when (currentTab) {
                AppTab.GALLERY -> GalleryScreen(apiClient = app.apiClient)
                AppTab.ALBUMS -> AlbumsScreen(apiClient = app.apiClient)
                AppTab.TRASH -> TrashScreen(apiClient = app.apiClient)
                AppTab.SETTINGS -> SettingsScreen(
                    secureStore = app.secureStore,
                    apiClient = app.apiClient,
                    syncRepository = app.syncRepository,
                    onOpenAdmin = { showAdmin = true },
                    onSignedOut = {
                        showAdmin = false
                        currentTab = AppTab.GALLERY
                    }
                )
            }
        }
    }
}
