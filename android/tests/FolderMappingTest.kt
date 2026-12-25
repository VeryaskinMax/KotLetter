package ru.kotletter.android

import org.json.JSONArray
import org.json.JSONObject

private fun checkMappings() {
    val inbox = FolderMapping("INBOX", INBOX, "/", true, true)
    val label = FolderMapping("[Gmail]/All Mail", "Archive", "/", true, true)
    val alias = FolderMapping("Projects", "Archive", "/", true, true)
    val group = FolderMapping("[Gmail]", "[Gmail]", "/", false, false)
    val initial = listOf(inbox, label, alias, group)
    check(initial.validateMapping(initial))
    val merged = listOf(inbox, label.copy(local = INBOX), alias, group)
    check(merged.validateMapping(initial))
    val encoded = JSONArray(merged.encodeMapping().decodeToString())
    check(encoded.length() == 4)
    check(encoded.getJSONObject(0).getString("Local") == INBOX)
    check(encoded.getJSONObject(1).getString("Local") == INBOX)
    check(encoded.getJSONObject(1).getString("Remote") == label.remote)
    check(!encoded.getJSONObject(3).getBoolean("Selected"))

    // Selecting fewer sources is allowed. Deleting a row or changing the
    // identity or capabilities of a source is not.
    check(listOf(inbox, label.copy(selected = false), alias, group).validateMapping(initial))
    check(!initial.dropLast(1).validateMapping(initial))
    check(!listOf(inbox, alias, alias, group).validateMapping(initial))
    check(!listOf(inbox, label.copy(delimiter = "."), alias, group).validateMapping(initial))
    check(!listOf(inbox, label, alias, group.copy(selected = true)).validateMapping(initial))
    check(!listOf(inbox, label, alias, group.copy(selectable = true)).validateMapping(initial))
    check(!listOf(inbox.copy(selected = false), label.copy(local = INBOX), alias, group).validateMapping(initial))
    check(!listOf(inbox.copy(local = "Other"), label.copy(local = INBOX), alias, group).validateMapping(initial))
    check(!listOf(label, alias, group).validateMapping(listOf(label, alias, group)))
    for (path in listOf("", " ", "A//B", "A/../B", "./A", "A/", "A\nB")) {
        check(!listOf(inbox, label.copy(local = path), alias, group).validateMapping(initial))
    }
}

private fun checkSnapshots() {
    // INBOX and All Mail overlap. The menu shows the core's visible totals
    // while diagnostics keep both sets of verification data intact.
    val sources = JSONObject("""
        {"folders":[
          {"remote":"INBOX","local":"Входящие","loaded":8,"server":8,"unread":3,
           "skipped":0,"headersOnly":0,"validity":1,"idDigest":"first","localLoaded":11,"localUnread":4},
          {"remote":"[Gmail]/All Mail","local":"Входящие","loaded":10,"server":10,"unread":4,
           "skipped":0,"headersOnly":0,"validity":2,"idDigest":"second","localLoaded":11,"localUnread":4},
          {"remote":"Projects","local":"Входящие/Work","loaded":1,"server":5,"unread":1,
           "skipped":0,"headersOnly":0,"validity":3}
        ]}
    """).folderSnapshots()
    val paths = sources.localFolders()
    check(paths.size == 2)
    val mixed = JSONObject("""
        {"folders":[
          {"remote":"Old","local":"Old","hidden":true,"loaded":9,"server":9,"unread":3,
           "skipped":0,"headersOnly":0,"validity":1},
          {"remote":"","local":"New","loaded":9,"server":9,"unread":3,
           "skipped":0,"headersOnly":0,"validity":0}
        ]}
    """).folderSnapshots()
    check(mixed.first().hidden && mixed.localFolders() == mapOf("New" to LocalFolder(9, 9, 3, 0)))
    check(paths[INBOX] == LocalFolder(11, -1, 4, 2))
    check(paths["$INBOX/Work"] == LocalFolder(1, 5, 1, 1))
    check(sources.reversed().localFolders() == paths)
    check(sources.map { it.loaded } == listOf(8, 10, 1))
    check(sources.map { it.unread } == listOf(3, 4, 1))
    check(sources.map { it.validity } == listOf(1L, 2L, 3L))
    check(sources.map { it.ids } == listOf("first", "second", ""))
    check(folderTree(paths.keys, emptySet()).map { it.path } == listOf(INBOX, "$INBOX/Work"))

    // A server refresh must preserve mappings by remote name, even for
    // two sources of one path. Deselecting either must not reselect it.
    val response = JSONArray("""
        [{"Remote":"[Gmail]/All Mail","Local":"Archive","Delimiter":"/","Selectable":true},
         {"Remote":"INBOX","Local":"Входящие","Delimiter":"/","Selectable":true},
         {"Remote":"Projects","Local":"Projects","Delimiter":"/","Selectable":true},
         {"Remote":"New","Local":"New","Delimiter":"/","Selectable":true}]
    """)
    val confirmed = response.folderChoices(sources, configured = true)
    check(confirmed.filter { it.selected }.map { it.local } == listOf(INBOX, INBOX, "$INBOX/Work"))
    check(confirmed.first().remote == "INBOX")
    check(!confirmed.last().selected)
    val reduced = response.folderChoices(sources.filterNot { it.remote == "[Gmail]/All Mail" }, configured = true)
    check(reduced.filter { it.selected }.map { it.remote } == listOf("INBOX", "Projects"))
    check(reduced.validateMapping(confirmed))
    check(response.folderChoices(emptyList(), configured = false).all { it.selected })
}

private fun checkMoveTargets() {
    val single = LocalFolder(0, 0, 0, 1)
    val combined = LocalFolder(0, -1, 0, 2)
    val folders = mapOf(
        INBOX to combined, "Archive" to combined, "Archive/Work" to single,
        "Team/New" to single, "Черновики" to single, "Корзина" to single,
    )
    check(folders.moveTargets(INBOX).map { it.path } == listOf("Archive/Work", "Team/New", "Корзина"))
    check(!folders.canMoveTo("Team/New", INBOX))
    check(!folders.canMoveTo("Team/New", "Team/New"))
    check(!folders.canMoveTo(INBOX, "Team"))
    check(!folders.canMoveTo(INBOX, "Черновики"))
    check(folders.canMoveTo(INBOX, "Корзина"))
    check(!(folders + ("Корзина" to combined)).canMoveTo(INBOX, "Корзина"))
    check((folders + (INBOX to single)).canMoveTo("Team/New", INBOX))
}

fun main() {
    checkMappings()
    checkSnapshots()
    checkMoveTargets()
}
