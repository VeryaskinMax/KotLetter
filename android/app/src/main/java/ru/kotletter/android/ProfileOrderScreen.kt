package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import kotlin.math.roundToInt

@Composable
internal fun ProfileOrderScreen(model: InboxModel, close: () -> Unit) {
    val profiles = remember(model.profiles) { model.profiles.associateBy { it.id } }
    val original = profiles.keys.toList()
    if (original.size < 2) {
        LaunchedEffect(Unit) { close() }
        return
    }
    var pending by rememberSaveable(original) { mutableStateOf<List<String>>(original) }
    val order = pending.takeIf { it.size == original.size && it.toSet() == profiles.keys } ?: original
    fun move(from: Int, to: Int) {
        if (from != to) pending = ArrayList(order).apply { add(to, removeAt(from)) }
    }

    BackHandler(onBack = close)
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        Row(Modifier.fillMaxWidth().padding(6.dp), verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back, onClick = close)
            Label(stringResource(R.string.profile_order), 21, weight = FontWeight.Bold, lines = 2)
        }
        Divider()
        Label(stringResource(R.string.profile_order_hint), 14, Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
            Ink.muted, lines = 3)
        val scroll = rememberScrollState()
        val height = with(LocalDensity.current) { maxOf(68.dp, (62 * fontScale).dp) }
        val row = with(LocalDensity.current) { height.roundToPx() }
        var source by remember { mutableIntStateOf(-1) }
        var distance by remember { mutableFloatStateOf(0f) }
        val target = (source + (distance / row).roundToInt()).coerceIn(0, order.lastIndex)
        val up = stringResource(R.string.profile_order_up)
        val down = stringResource(R.string.profile_order_down)

        // Keep the handle under the finger while scrolling through a long profile list.
        LaunchedEffect(source) {
            if (source < 0) return@LaunchedEffect
            while (true) {
                withFrameNanos { }
                val y = source * row + distance - scroll.value
                val amount = when {
                    y < 0 -> y
                    y + row > scroll.viewportSize -> y + row - scroll.viewportSize
                    else -> continue
                }
                val consumed = scroll.scrollBy(amount.coerceIn(-row / 8f, row / 8f))
                distance += consumed
            }
        }
        Column(Modifier.fillMaxWidth().weight(1f).verticalScroll(scroll).padding(horizontal = 12.dp)) {
            order.forEachIndexed { index, id -> key(id) {
                val profile = profiles.getValue(id)
                val dragged = index == source
                val offset = when {
                    source < 0 -> 0
                    dragged -> distance.roundToInt()
                    index in (source + 1)..target -> -row
                    index in target until source -> row
                    else -> 0
                }
                Row(Modifier.fillMaxWidth().height(height).zIndex(if (dragged) 1f else 0f)
                    .offset { IntOffset(0, offset) }
                    .background(if (dragged) Ink.top else Ink.paper, RoundedCornerShape(14.dp))
                    .padding(start = 8.dp), verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    ProviderIcon(profile.provider)
                    Column(Modifier.weight(1f)) {
                        Label(profile.title, 16, weight = FontWeight.SemiBold, lines = if (profile.name.isBlank()) 2 else 1)
                        if (profile.title != profile.address) Label(profile.address, 14, color = Ink.muted)
                    }
                    val description = stringResource(R.string.profile_order_drag, profile.address)
                    Box(Modifier.size(48.dp).semantics {
                        contentDescription = description
                        customActions = buildList {
                            if (index > 0) add(CustomAccessibilityAction(up) { move(index, index - 1); true })
                            if (index < order.lastIndex) add(CustomAccessibilityAction(down) { move(index, index + 1); true })
                        }
                    }.pointerInput(order, row) {
                        detectVerticalDragGestures(
                            onDragStart = { source = index; distance = 0f },
                            onDragEnd = {
                                val end = (index + (distance / row).roundToInt()).coerceIn(0, order.lastIndex)
                                source = -1
                                move(index, end)
                            },
                            onDragCancel = { source = -1 },
                        ) { change, dy -> change.consume(); distance += dy }
                    }, contentAlignment = Alignment.Center) {
                        Icon(Glyph.Menu, if (dragged) Ink.link else Ink.muted)
                    }
                }
            } }
        }
        Box(Modifier.padding(16.dp)) {
            PrimaryButton(stringResource(R.string.profile_order_save),
                order != original && source < 0 && !model.settingsBusy) {
                model.reorderProfiles(order)
                close()
            }
        }
    }
}
