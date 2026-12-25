package ru.kotletter.android

import android.app.DatePickerDialog
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import java.time.LocalDate
import java.time.format.DateTimeFormatter
import java.util.Locale

private val filterDate = DateTimeFormatter.ofPattern("dd.MM.uuuu", Locale.ROOT)

@Composable
internal fun SearchFiltersEditor(initial: SearchFilters, apply: (SearchFilters) -> Unit, dismiss: () -> Unit) {
    // Keep uncommitted text out of saved-instance state and the live search.
    val from = remember(initial) { TextFieldState(initial.from) }
    val to = remember(initial) { TextFieldState(initial.to) }
    val subject = remember(initial) { TextFieldState(initial.subject) }
    var draft by remember(initial) { mutableStateOf(initial) }
    val focus = LocalFocusManager.current
    val invalid = draft.since?.let { draft.through?.isBefore(it) } == true
    BackHandler(onBack = dismiss)
    Column(Modifier.fillMaxSize().background(Ink.paper).statusBarsPadding().imePadding()) {
        Row(Modifier.fillMaxWidth().padding(start = 6.dp, end = 12.dp, top = 4.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back, onClick = dismiss)
            Label(stringResource(R.string.find_filters_title), 20, Modifier.weight(1f),
                weight = FontWeight.Bold, lines = 2)
            Label(stringResource(R.string.find_filters_reset), 15,
                Modifier.clip(CircleShape).clickable(role = Role.Button) {
                    focus.clearFocus()
                    from.clearText()
                    to.clearText()
                    subject.clearText()
                    draft = SearchFilters()
                }.padding(horizontal = 10.dp, vertical = 14.dp), color = Ink.link, weight = FontWeight.Medium)
        }
        Divider()
        Column(Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp, vertical = 16.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            val person = stringResource(R.string.find_filters_person)
            AccountField(R.string.find_filters_from, person, from, KeyboardType.Text, true)
            AccountField(R.string.find_filters_to, person, to, KeyboardType.Text, true)
            AccountField(R.string.out_subject, stringResource(R.string.find_filters_phrase),
                subject, KeyboardType.Text, true)
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.Bottom) {
                DateField(R.string.find_filters_since, R.string.find_filters_clear_since, draft.since,
                    Modifier.weight(1f)) { draft = draft.copy(since = it) }
                DateField(R.string.find_filters_through, R.string.find_filters_clear_through, draft.through,
                    Modifier.weight(1f)) { draft = draft.copy(through = it) }
            }
            Column(Modifier.fillMaxWidth().background(Ink.top, RoundedCornerShape(16.dp))
                .padding(horizontal = 15.dp, vertical = 4.dp)) {
                ProfileCheck(R.string.unread, draft.unread, true) { draft = draft.copy(unread = it) }
                Divider()
                ProfileCheck(R.string.important, draft.important, true) { draft = draft.copy(important = it) }
                Divider()
                ProfileCheck(R.string.find_filters_files, draft.attachments, true) { draft = draft.copy(attachments = it) }
            }
        }
        Divider()
        Box(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 12.dp)) {
            if (invalid) {
                Label(stringResource(R.string.find_filters_date_error), 15, Modifier.padding(vertical = 6.dp),
                    color = Ink.error, lines = Int.MAX_VALUE)
            } else {
                PrimaryButton(stringResource(R.string.find_filters_apply)) {
                    focus.clearFocus()
                    apply(draft.copy(from = from.text.toString().trim(), to = to.text.toString().trim(),
                        subject = subject.text.toString().trim()))
                }
            }
        }
    }
}

@Composable
private fun DateField(label: Int, clear: Int, date: LocalDate?, modifier: Modifier, change: (LocalDate?) -> Unit) {
    val focus = LocalFocusManager.current
    val context = LocalContext.current
    var open by remember { mutableStateOf(false) }
    val title = stringResource(label)
    Column(modifier, verticalArrangement = Arrangement.spacedBy(7.dp)) {
        Label(title, 14, weight = FontWeight.Medium, lines = 2)
        val shape = RoundedCornerShape(15.dp)
        Row(Modifier.fillMaxWidth().clip(shape).border(1.dp, Ink.line, shape),
            verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.weight(1f).heightIn(min = 52.dp).semantics { contentDescription = title }
                .clickable(role = Role.Button) {
                    focus.clearFocus()
                    open = true
                }.padding(start = 12.dp), contentAlignment = Alignment.CenterStart) {
                Label(date?.format(filterDate) ?: stringResource(R.string.find_filters_any_date),
                    15, color = if (date == null) Ink.muted else Ink.primary, lines = 2)
            }
            if (date != null) Action(Glyph.Clear, clear, Ink.muted) { change(null) }
        }
    }
    val protection = (androidx.activity.compose.LocalActivity.current as? MainActivity)?.appLock
    if (open) DisposableEffect(context) {
        val value = date ?: LocalDate.now()
        val picker = DatePickerDialog(context, { _, year, month, day ->
            change(LocalDate.of(year, month + 1, day))
        }, value.year, value.monthValue - 1, value.dayOfMonth)
        picker.setOnDismissListener { open = false }
        val untrack = picker.window?.let { protection?.track(it) }
        picker.show()
        onDispose {
            untrack?.invoke()
            picker.dismiss()
        }
    }
}

@Composable
internal fun ActiveSearchFilters(filters: SearchFilters, update: (SearchFilters) -> Unit) {
    if (filters.count == 0) return
    Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 14.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        if (filters.from.isNotBlank()) FilterChip(stringResource(R.string.find_filters_from_chip, filters.from)) {
            update(filters.copy(from = ""))
        }
        if (filters.to.isNotBlank()) FilterChip(stringResource(R.string.find_filters_to_chip, filters.to)) {
            update(filters.copy(to = ""))
        }
        if (filters.subject.isNotBlank()) FilterChip(stringResource(R.string.find_filters_subject_chip, filters.subject)) {
            update(filters.copy(subject = ""))
        }
        filters.since?.let { day ->
            FilterChip(stringResource(R.string.find_filters_since_chip, day.format(filterDate))) {
                update(filters.copy(since = null))
            }
        }
        filters.through?.let { day ->
            FilterChip(stringResource(R.string.find_filters_through_chip, day.format(filterDate))) {
                update(filters.copy(through = null))
            }
        }
        if (filters.unread) FilterChip(stringResource(R.string.unread)) { update(filters.copy(unread = false)) }
        if (filters.important) FilterChip(stringResource(R.string.important)) { update(filters.copy(important = false)) }
        if (filters.attachments) FilterChip(stringResource(R.string.find_filters_files)) {
            update(filters.copy(attachments = false))
        }
    }
}

@Composable
private fun FilterChip(text: String, remove: () -> Unit) {
    Box(Modifier.heightIn(min = 48.dp).clickable(role = Role.Button,
        onClickLabel = stringResource(R.string.find_filters_remove), onClick = remove),
        contentAlignment = Alignment.Center) {
        Row(Modifier.background(Ink.link.copy(alpha = .10f), CircleShape)
            .padding(start = 12.dp, end = 9.dp, top = 7.dp, bottom = 7.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            Label(text, 14, Modifier.widthIn(max = 220.dp), color = Ink.link, weight = FontWeight.Medium)
            Icon(Glyph.Clear, Ink.link, 16)
        }
    }
}
