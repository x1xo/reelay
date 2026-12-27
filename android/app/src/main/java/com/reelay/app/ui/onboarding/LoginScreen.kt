package com.reelay.app.ui.onboarding

import android.Manifest
import android.content.pm.PackageManager
import android.util.Size
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.QrCodeScanner
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.reelay.app.BuildConfig
import com.reelay.app.core.ApiClient
import com.reelay.app.core.QrPayload
import com.reelay.app.core.isAllowedServerBaseUrl
import kotlinx.coroutines.launch
import kotlinx.serialization.json.Json
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

@Composable
fun LoginScreen(
    apiClient: ApiClient,
    onAuthenticated: () -> Unit
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    var showScanner by remember { mutableStateOf(false) }
    var showPasswordForm by remember { mutableStateOf(false) }
    var serverUrl by remember { mutableStateOf("https://") }
    var email by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    var loading by remember { mutableStateOf(false) }
    var errorMsg by remember { mutableStateOf<String?>(null) }

    val json = remember { Json { ignoreUnknownKeys = true } }

    fun handleQrString(raw: String) {
        if (loading) return
        showScanner = false
        val parsed = runCatching { json.decodeFromString<QrPayload>(raw.trim()) }.getOrNull()
        if (parsed == null || parsed.token.isBlank() || !isAllowedServerBaseUrl(parsed.server)) {
            errorMsg = if (BuildConfig.DEBUG) {
                "Invalid Reelay QR code (must contain an HTTPS server URL or a local HTTP URL, plus a one-time token)."
            } else {
                "Invalid Reelay QR code (must contain HTTPS server URL and one-time token)."
            }
            return
        }
        loading = true
        errorMsg = null
        scope.launch {
            runCatching {
                apiClient.exchangeQr(parsed.server, parsed.token)
            }.onSuccess {
                loading = false
                onAuthenticated()
            }.onFailure { err ->
                loading = false
                errorMsg = err.message ?: "QR onboarding failed"
            }
        }
    }

    val cameraPermissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (granted) {
            errorMsg = null
            showScanner = true
        } else {
            errorMsg = "Camera permission is required to scan your onboarding QR code."
        }
    }

    if (showScanner) {
        QrScannerOverlay(
            onDecoded = { handleQrString(it) },
            onClose = { showScanner = false }
        )
        return
    }

    Surface(
        color = MaterialTheme.colorScheme.background,
        modifier = Modifier.fillMaxSize()
    ) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 28.dp, vertical = 48.dp),
            verticalArrangement = Arrangement.Center,
            horizontalAlignment = Alignment.CenterHorizontally
        ) {
            Box(
                modifier = Modifier
                    .size(44.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .background(MaterialTheme.colorScheme.primary)
            )
            Spacer(Modifier.height(18.dp))
            Text(
                text = "Reelay",
                style = MaterialTheme.typography.headlineSmall,
                color = MaterialTheme.colorScheme.onBackground
            )
            Spacer(Modifier.height(6.dp))
            Text(
                text = "Private, full-fidelity gallery backup",
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )

            Spacer(Modifier.height(36.dp))

            Button(
                onClick = {
                    val granted = ContextCompat.checkSelfPermission(
                        context, Manifest.permission.CAMERA
                    ) == PackageManager.PERMISSION_GRANTED
                    if (granted) {
                        errorMsg = null
                        showScanner = true
                    } else {
                        cameraPermissionLauncher.launch(Manifest.permission.CAMERA)
                    }
                },
                enabled = !loading,
                shape = RoundedCornerShape(12.dp),
                modifier = Modifier
                    .fillMaxWidth()
                    .height(52.dp)
            ) {
                if (loading) {
                    CircularProgressIndicator(
                        color = MaterialTheme.colorScheme.onPrimary,
                        strokeWidth = 2.dp,
                        modifier = Modifier.size(20.dp)
                    )
                } else {
                    Icon(Icons.Rounded.QrCodeScanner, contentDescription = null)
                    Spacer(Modifier.size(10.dp))
                    Text("Scan QR Code")
                }
            }

            Spacer(Modifier.height(12.dp))
            Text(
                text = "Decoded offline on-device. Single-use token over HTTPS.",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )

            Spacer(Modifier.height(24.dp))
            TextButton(onClick = { showPasswordForm = !showPasswordForm }) {
                Text(if (showPasswordForm) "Hide password sign-in" else "Use email & password instead")
            }

            AnimatedVisibility(visible = showPasswordForm) {
                Surface(
                    shape = RoundedCornerShape(14.dp),
                    color = MaterialTheme.colorScheme.surface,
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(top = 8.dp)
                ) {
                    Column(modifier = Modifier.padding(18.dp)) {
                        OutlinedTextField(
                            value = serverUrl,
                            onValueChange = { serverUrl = it },
                            label = { Text(if (BuildConfig.DEBUG) "Server URL" else "Server HTTPS URL") },
                            placeholder = {
                                Text(
                                    if (BuildConfig.DEBUG) {
                                        "https://... or http://192.168.x.x:8080"
                                    } else {
                                        "https://photos.example.com"
                                    }
                                )
                            },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth()
                        )
                        if (BuildConfig.DEBUG) {
                            Spacer(Modifier.height(4.dp))
                            Text(
                                "Debug build: local http:// addresses are allowed for testing. Release builds require HTTPS.",
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant
                            )
                        }
                        Spacer(Modifier.height(10.dp))
                        OutlinedTextField(
                            value = email,
                            onValueChange = { email = it },
                            label = { Text("Email") },
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth()
                        )
                        Spacer(Modifier.height(10.dp))
                        OutlinedTextField(
                            value = password,
                            onValueChange = { password = it },
                            label = { Text("Password") },
                            visualTransformation = PasswordVisualTransformation(),
                            singleLine = true,
                            modifier = Modifier.fillMaxWidth()
                        )
                        Spacer(Modifier.height(16.dp))
                        Button(
                            onClick = {
                                loading = true
                                errorMsg = null
                                scope.launch {
                                    runCatching {
                                        apiClient.loginWithPassword(serverUrl, email, password)
                                    }.onSuccess {
                                        password = ""
                                        loading = false
                                        onAuthenticated()
                                    }.onFailure { err ->
                                        loading = false
                                        errorMsg = err.message ?: "Sign-in failed"
                                    }
                                }
                            },
                            enabled = !loading && email.isNotBlank() && password.isNotEmpty() && isAllowedServerBaseUrl(serverUrl),
                            shape = RoundedCornerShape(10.dp),
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(46.dp)
                        ) {
                            Text("Sign in")
                        }
                    }
                }
            }

            if (errorMsg != null) {
                Spacer(Modifier.height(16.dp))
                Surface(
                    color = MaterialTheme.colorScheme.errorContainer,
                    shape = RoundedCornerShape(10.dp),
                    modifier = Modifier.fillMaxWidth()
                ) {
                    Text(
                        text = errorMsg!!,
                        color = MaterialTheme.colorScheme.onErrorContainer,
                        style = MaterialTheme.typography.bodySmall,
                        modifier = Modifier.padding(12.dp)
                    )
                }
            }
        }
    }
}

/**
 * Offline on-device QR scanner using CameraX + ZXing MultiFormatReader.
 * No camera frames or QR images ever leave the device.
 */
@Composable
private fun QrScannerOverlay(
    onDecoded: (String) -> Unit,
    onClose: () -> Unit
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val handled = remember { AtomicBoolean(false) }
    val executor = remember { Executors.newSingleThreadExecutor() }

    DisposableEffect(Unit) {
        onDispose { executor.shutdown() }
    }

    Box(modifier = Modifier.fillMaxSize().background(Color.Black)) {
        AndroidView(
            factory = { ctx ->
                val previewView = PreviewView(ctx)
                val cameraProviderFuture = ProcessCameraProvider.getInstance(ctx)
                cameraProviderFuture.addListener({
                    val provider = cameraProviderFuture.get()
                    val preview = Preview.Builder().build().apply {
                        setSurfaceProvider(previewView.surfaceProvider)
                    }
                    val analysis = ImageAnalysis.Builder()
                        .setTargetResolution(Size(1280, 720))
                        .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                        .build()

                    val reader = MultiFormatReader().apply {
                        setHints(
                            mapOf(
                                DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE),
                                DecodeHintType.TRY_HARDER to true,
                                DecodeHintType.ALSO_INVERTED to true
                            )
                        )
                    }

                    analysis.setAnalyzer(executor) { imageProxy: ImageProxy ->
                        try {
                            if (handled.get()) return@setAnalyzer
                            val text = decodeQrFrame(imageProxy, reader)
                            if (text != null && handled.compareAndSet(false, true)) {
                                ContextCompat.getMainExecutor(ctx).execute { onDecoded(text) }
                            }
                        } finally {
                            imageProxy.close()
                        }
                    }

                    runCatching {
                        provider.unbindAll()
                        provider.bindToLifecycle(
                            lifecycleOwner,
                            CameraSelector.DEFAULT_BACK_CAMERA,
                            preview,
                            analysis
                        )
                    }
                }, ContextCompat.getMainExecutor(ctx))
                previewView
            },
            modifier = Modifier.fillMaxSize()
        )

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .align(Alignment.TopCenter)
                .background(Color.Black.copy(alpha = 0.5f))
                .padding(horizontal = 12.dp, vertical = 16.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            IconButton(onClick = onClose) {
                Icon(Icons.Rounded.Close, contentDescription = "Close scanner", tint = Color.White)
            }
            Text(
                text = "Point at your Reelay QR code",
                color = Color.White,
                style = MaterialTheme.typography.titleMedium
            )
        }
    }
}

private fun decodeQrFrame(image: ImageProxy, reader: MultiFormatReader): String? {
    val plane = image.planes.firstOrNull() ?: return null
    val width = image.width
    val height = image.height
    val rowStride = plane.rowStride
    val pixelStride = plane.pixelStride
    val buffer = plane.buffer.duplicate()

    // YUV_420_888 rows are commonly padded to a larger rowStride. Copying the
    // raw buffer and treating it as width*height corrupts every row after the
    // first and silently breaks QR decoding on many camera pipelines.
    val luminance = ByteArray(width * height)
    if (pixelStride == 1) {
        for (row in 0 until height) {
            val rowOffset = row * rowStride
            if (rowOffset + width > buffer.limit()) return null
            buffer.position(rowOffset)
            buffer.get(luminance, row * width, width)
        }
    } else {
        for (row in 0 until height) {
            for (col in 0 until width) {
                val offset = row * rowStride + col * pixelStride
                if (offset >= buffer.limit()) return null
                luminance[row * width + col] = buffer.get(offset)
            }
        }
    }

    return runCatching {
        val source = PlanarYUVLuminanceSource(
            luminance,
            width,
            height,
            0,
            0,
            width,
            height,
            false
        )
        val bitmap = BinaryBitmap(HybridBinarizer(source))
        val result = reader.decodeWithState(bitmap)
        reader.reset()
        result.text
    }.getOrElse {
        reader.reset()
        null
    }
}
