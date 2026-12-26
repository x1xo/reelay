package com.reelay.app.core

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

@Serializable
data class StoredSession(
    val serverUrl: String,
    val accessToken: String,
    val accessExpiresAt: String,
    val refreshToken: String,
    val refreshExpiresAt: String,
    val deviceId: String,
    val userId: String,
    val displayName: String,
    val email: String = "",
    val role: String = "user",
    val chunkSizeBytes: Long = 16L * 1024L * 1024L
)

data class SyncSettings(
    val wifiOnly: Boolean = true,
    val chargingOnly: Boolean = false,
    val deletePropagationEnabled: Boolean = false, // OFF by default (safe default!)
    val syncPaused: Boolean = false,
    val selectedFolders: Set<String> = emptySet(), // Empty = all detected media folders
    val lastSyncEpochMs: Long = 0L,
    val lastSyncMessage: String = "Not synced yet"
)

/**
 * Encrypts device auth tokens using an Android Keystore-backed AES-256-GCM key.
 * Raw tokens are NEVER written to plain SharedPreferences or logs.
 */
class SecureStore(context: Context) {
    private val appContext = context.applicationContext
    private val vaultPrefs = appContext.getSharedPreferences(VAULT_PREFS, Context.MODE_PRIVATE)
    private val settingsPrefs = appContext.getSharedPreferences(SETTINGS_PREFS, Context.MODE_PRIVATE)
    private val json = Json { ignoreUnknownKeys = true }

    private val _session = MutableStateFlow<StoredSession?>(loadSessionInternal())
    val sessionFlow: StateFlow<StoredSession?> = _session.asStateFlow()

    private val _settings = MutableStateFlow(loadSettingsInternal())
    val settingsFlow: StateFlow<SyncSettings> = _settings.asStateFlow()

    @Synchronized
    fun currentSession(): StoredSession? = _session.value

    @Synchronized
    fun saveSession(session: StoredSession) {
        val plaintext = json.encodeToString(session).toByteArray(Charsets.UTF_8)
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKey())
        val iv = cipher.iv
        val ciphertext = cipher.doFinal(plaintext)
        val combined = ByteArray(iv.size + ciphertext.size)
        System.arraycopy(iv, 0, combined, 0, iv.size)
        System.arraycopy(ciphertext, 0, combined, iv.size, ciphertext.size)
        val encoded = Base64.encodeToString(combined, Base64.NO_WRAP)
        vaultPrefs.edit().putString(KEY_SESSION_BLOB, encoded).apply()
        _session.value = session
    }

    @Synchronized
    fun clearSession() {
        vaultPrefs.edit().remove(KEY_SESSION_BLOB).apply()
        _session.value = null
    }

    @Synchronized
    fun currentSettings(): SyncSettings = _settings.value

    @Synchronized
    fun updateSettings(transform: (SyncSettings) -> SyncSettings) {
        val next = transform(_settings.value)
        settingsPrefs.edit()
            .putBoolean(KEY_WIFI_ONLY, next.wifiOnly)
            .putBoolean(KEY_CHARGING_ONLY, next.chargingOnly)
            .putBoolean(KEY_DELETE_PROPAGATION, next.deletePropagationEnabled)
            .putBoolean(KEY_SYNC_PAUSED, next.syncPaused)
            .putStringSet(KEY_SELECTED_FOLDERS, next.selectedFolders)
            .putLong(KEY_LAST_SYNC_MS, next.lastSyncEpochMs)
            .putString(KEY_LAST_SYNC_MSG, next.lastSyncMessage)
            .apply()
        _settings.value = next
    }

    private fun loadSessionInternal(): StoredSession? {
        val encoded = vaultPrefs.getString(KEY_SESSION_BLOB, null) ?: return null
        return runCatching {
            val combined = Base64.decode(encoded, Base64.NO_WRAP)
            if (combined.size <= GCM_IV_LEN) return null
            val iv = combined.copyOfRange(0, GCM_IV_LEN)
            val ciphertext = combined.copyOfRange(GCM_IV_LEN, combined.size)
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, getOrCreateKey(), GCMParameterSpec(GCM_TAG_BITS, iv))
            val plaintext = cipher.doFinal(ciphertext)
            json.decodeFromString<StoredSession>(String(plaintext, Charsets.UTF_8))
        }.getOrElse {
            // Key invalidated (e.g. hardware reset); clear cleanly so user re-onboards.
            vaultPrefs.edit().remove(KEY_SESSION_BLOB).apply()
            null
        }
    }

    private fun loadSettingsInternal(): SyncSettings = SyncSettings(
        wifiOnly = settingsPrefs.getBoolean(KEY_WIFI_ONLY, true),
        chargingOnly = settingsPrefs.getBoolean(KEY_CHARGING_ONLY, false),
        deletePropagationEnabled = settingsPrefs.getBoolean(KEY_DELETE_PROPAGATION, false),
        syncPaused = settingsPrefs.getBoolean(KEY_SYNC_PAUSED, false),
        selectedFolders = settingsPrefs.getStringSet(KEY_SELECTED_FOLDERS, emptySet())?.toSet() ?: emptySet(),
        lastSyncEpochMs = settingsPrefs.getLong(KEY_LAST_SYNC_MS, 0L),
        lastSyncMessage = settingsPrefs.getString(KEY_LAST_SYNC_MSG, "Not synced yet") ?: "Not synced yet"
    )

    private fun getOrCreateKey(): SecretKey {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        val existing = ks.getKey(KEY_ALIAS, null)
        if (existing is SecretKey) return existing

        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        gen.init(
            KeyGenParameterSpec.Builder(
                KEY_ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    companion object {
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val KEY_ALIAS = "reelay_vault_key_v1"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"
        private const val GCM_IV_LEN = 12
        private const val GCM_TAG_BITS = 128

        private const val VAULT_PREFS = "reelay_encrypted_vault"
        private const val KEY_SESSION_BLOB = "session_v1"

        private const val SETTINGS_PREFS = "reelay_settings"
        private const val KEY_WIFI_ONLY = "wifi_only"
        private const val KEY_CHARGING_ONLY = "charging_only"
        private const val KEY_DELETE_PROPAGATION = "delete_propagation_enabled"
        private const val KEY_SYNC_PAUSED = "sync_paused"
        private const val KEY_SELECTED_FOLDERS = "selected_folders"
        private const val KEY_LAST_SYNC_MS = "last_sync_epoch_ms"
        private const val KEY_LAST_SYNC_MSG = "last_sync_message"
    }
}
