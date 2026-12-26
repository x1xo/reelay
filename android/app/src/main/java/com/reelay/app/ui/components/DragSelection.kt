package com.reelay.app.ui.components

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.withTimeoutOrNull

private val AUTO_SCROLL_EDGE = 72.dp
private val AUTO_SCROLL_STEP = 6.dp

/**
 * Adds the gallery-style "press, hold, then drag" selection gesture to a LazyVerticalGrid.
 *
 * A normal tap is left for the tile's click handler. A long press selects the tile under the
 * finger. Dragging within that row selects tiles along the finger path; once the drag reaches a
 * different row, every whole row between the start row and the current row is selected. Holding
 * near the top or bottom edge scrolls the grid while continuing to select newly exposed rows.
 */
@Composable
fun rememberDragSelectionModifier(
    gridState: LazyGridState,
    rowForId: Map<String, Int>,
    rows: List<Set<String>>,
    enabled: Boolean = true,
    onSelect: (Set<String>) -> Unit
): Modifier {
    val density = LocalDensity.current
    val edgePx = with(density) { AUTO_SCROLL_EDGE.toPx() }
    val stepPx = with(density) { AUTO_SCROLL_STEP.toPx() }
    val rowForIdState = rememberUpdatedState(rowForId)
    val rowsState = rememberUpdatedState(rows)
    val enabledState = rememberUpdatedState(enabled)
    val onSelectState = rememberUpdatedState(onSelect)
    val gridCoordinates = remember { mutableStateOf<LayoutCoordinates?>(null) }
    val anchorRowState = remember { mutableStateOf<Int?>(null) }
    var autoScrollDirection by remember { mutableStateOf(0) }
    var pointerRootPosition by remember { mutableStateOf<Offset?>(null) }

    fun tilesAlong(startRoot: Offset, endRoot: Offset): Set<String> {
        val coordinates = gridCoordinates.value ?: return emptySet()
        val selectable = rowForIdState.value
        if (selectable.isEmpty()) return emptySet()

        val found = HashSet<String>()
        for (item in gridState.layoutInfo.visibleItemsInfo) {
            val key = item.key as? String ?: continue
            if (key !in selectable) continue
            val topLeft = coordinates.localToRoot(
                Offset(item.offset.x.toFloat(), item.offset.y.toFloat())
            )
            val bottomRight = coordinates.localToRoot(
                Offset(
                    (item.offset.x + item.size.width).toFloat(),
                    (item.offset.y + item.size.height).toFloat()
                )
            )
            if (segmentIntersectsRect(startRoot, endRoot, Rect(topLeft, bottomRight))) {
                found.add(key)
            }
        }
        return found
    }

    fun tileIdAt(rootPosition: Offset): String? {
        val coordinates = gridCoordinates.value ?: return null
        val selectable = rowForIdState.value
        if (selectable.isEmpty()) return null

        for (item in gridState.layoutInfo.visibleItemsInfo) {
            val key = item.key as? String ?: continue
            if (key !in selectable) continue
            val topLeft = coordinates.localToRoot(
                Offset(item.offset.x.toFloat(), item.offset.y.toFloat())
            )
            val bottomRight = coordinates.localToRoot(
                Offset(
                    (item.offset.x + item.size.width).toFloat(),
                    (item.offset.y + item.size.height).toFloat()
                )
            )
            if (Rect(topLeft, bottomRight).contains(rootPosition)) return key
        }
        return null
    }

    fun rowsBetween(anchorRow: Int, currentRow: Int): Set<String> {
        val allRows = rowsState.value
        if (allRows.isEmpty()) return emptySet()
        val low = minOf(anchorRow, currentRow).coerceAtLeast(0)
        val high = maxOf(anchorRow, currentRow).coerceAtMost(allRows.lastIndex)
        if (low > high) return emptySet()
        val found = HashSet<String>()
        for (row in low..high) found.addAll(allRows[row])
        return found
    }

    fun selectAt(rootPosition: Offset, previousRoot: Offset?) {
        val found = HashSet<String>()
        if (previousRoot != null && previousRoot != rootPosition) {
            found.addAll(tilesAlong(previousRoot, rootPosition))
        }
        val anchorRow = anchorRowState.value
        if (anchorRow != null) {
            val currentId = tileIdAt(rootPosition)
            val currentRow = currentId?.let { rowForIdState.value[it] }
            if (currentRow != null && currentRow != anchorRow) {
                found.addAll(rowsBetween(anchorRow, currentRow))
            }
        }
        if (found.isNotEmpty()) onSelectState.value(found)
    }

    fun edgeDirection(rootPosition: Offset): Int {
        val coordinates = gridCoordinates.value ?: return 0
        val top = coordinates.positionInRoot().y
        val bottom = top + coordinates.size.height
        return when {
            rootPosition.y < top + edgePx -> -1
            rootPosition.y > bottom - edgePx -> 1
            else -> 0
        }
    }

    LaunchedEffect(autoScrollDirection) {
        val direction = autoScrollDirection
        if (direction == 0) return@LaunchedEffect
        while (true) {
            val position = pointerRootPosition ?: break
            if (!enabledState.value || edgeDirection(position) != direction) break
            val scrolled = gridState.scrollBy(direction * stepPx)
            selectAt(position, null)
            if (scrolled == 0f) delay(50) else delay(16)
        }
    }

    return Modifier
        .onGloballyPositioned { gridCoordinates.value = it }
        .pointerInput(gridState) {
            val longPressTimeout = viewConfiguration.longPressTimeoutMillis
            val touchSlop = viewConfiguration.touchSlop
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false)
                if (!enabledState.value) return@awaitEachGesture

                val downRoot = gridCoordinates.value?.localToRoot(down.position)
                    ?: return@awaitEachGesture
                val startId = tilesAlong(downRoot, downRoot).firstOrNull()
                    ?: return@awaitEachGesture
                val anchorRow = rowForIdState.value[startId]
                    ?: return@awaitEachGesture
                var lastRoot = downRoot
                var interrupted = false
                withTimeoutOrNull(longPressTimeout) {
                    while (true) {
                        val event = awaitPointerEvent(PointerEventPass.Initial)
                        val change = event.changes.firstOrNull { it.id == down.id }
                        if (change == null || !change.pressed || !enabledState.value) {
                            interrupted = true
                            break
                        }
                        if ((change.position - down.position).getDistance() > touchSlop) {
                            interrupted = true
                            break
                        }
                    }
                }
                if (interrupted) return@awaitEachGesture

                onSelectState.value(setOf(startId))
                anchorRowState.value = anchorRow
                pointerRootPosition = lastRoot
                autoScrollDirection = edgeDirection(lastRoot)

                try {
                    while (true) {
                        val event = awaitPointerEvent(PointerEventPass.Initial)
                        val change = event.changes.firstOrNull { it.id == down.id } ?: break
                        change.consume()
                        if (!change.pressed) break

                        val coordinates = gridCoordinates.value ?: break
                        val currentRoot = coordinates.localToRoot(change.position)
                        selectAt(currentRoot, lastRoot)
                        lastRoot = currentRoot
                        pointerRootPosition = currentRoot
                        autoScrollDirection = edgeDirection(currentRoot)
                    }
                } finally {
                    anchorRowState.value = null
                    pointerRootPosition = null
                    autoScrollDirection = 0
                }
            }
        }
}

private fun segmentIntersectsRect(start: Offset, end: Offset, rect: Rect): Boolean {
    if (rect.contains(start) || rect.contains(end)) return true
    val dx = end.x - start.x
    val dy = end.y - start.y
    var t0 = 0f
    var t1 = 1f

    fun clip(p: Float, q: Float): Boolean {
        if (p == 0f) return q >= 0f
        val r = q / p
        if (p < 0f) {
            if (r > t1) return false
            if (r > t0) t0 = r
        } else {
            if (r < t0) return false
            if (r < t1) t1 = r
        }
        return true
    }

    return clip(-dx, start.x - rect.left) &&
        clip(dx, rect.right - start.x) &&
        clip(-dy, start.y - rect.top) &&
        clip(dy, rect.bottom - start.y)
}
