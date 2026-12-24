package com.github.vshulcz.dejavu

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertTimeoutPreemptively
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.condition.DisabledOnOs
import org.junit.jupiter.api.condition.OS
import org.junit.jupiter.api.function.ThrowingSupplier
import org.junit.jupiter.api.io.TempDir
import java.io.File
import java.nio.file.Path
import java.time.Duration
import java.util.concurrent.TimeUnit

class DejaCliTest {

    private fun createExecutable(base: File, relativePath: String): File {
        val file = File(base, relativePath)
        file.parentFile?.mkdirs()
        file.writeText("stub")
        file.setExecutable(true)
        return file
    }

    @Test
    fun `candidatePaths includes winget and scoop locations on windows`(@TempDir tempDir: Path) {
        val root = tempDir.toFile()
        val home = File(root, "home")
        val localAppData = File(root, "localappdata")
        val scoop = File(root, "custom-scoop")
        val userProfile = File(root, "userprofile")

        val env = mapOf(
            "LOCALAPPDATA" to localAppData.absolutePath,
            "SCOOP" to scoop.absolutePath,
            "USERPROFILE" to userProfile.absolutePath,
        )

        val candidates = DejaCli.candidatePaths(
            isWindows = true,
            homeDir = home.absolutePath,
            env = env::get,
        )

        assertTrue(candidates.contains(File(home, ".config/deja/bin/deja-hook.exe")))
        assertTrue(candidates.contains(File(home, ".local/bin/deja.exe")))
        assertTrue(candidates.contains(File(home, "go/bin/deja.exe")))
        assertTrue(candidates.contains(File(home, ".cargo/bin/deja.exe")))
        assertTrue(candidates.contains(File(localAppData, "Programs/deja/deja.exe")))
        assertTrue(candidates.contains(File(localAppData, "Microsoft/WinGet/Links/deja.exe")))
        assertTrue(candidates.contains(File(scoop, "shims/deja.exe")))
        assertTrue(candidates.contains(File(userProfile, "scoop/shims/deja.exe")))
        assertFalse(candidates.contains(File("/usr/local/bin/deja")))
    }

    @Test
    fun `candidatePaths discovers winget and scoop even when homeDir is empty`(@TempDir tempDir: Path) {
        val root = tempDir.toFile()
        val localAppData = File(root, "localappdata")
        val scoop = File(root, "scoop")

        val env = mapOf(
            "LOCALAPPDATA" to localAppData.absolutePath,
            "SCOOP" to scoop.absolutePath,
        )

        val candidates = DejaCli.candidatePaths(
            isWindows = true,
            homeDir = "",
            env = env::get,
        )

        assertTrue(candidates.contains(File(localAppData, "Programs/deja/deja.exe")))
        assertTrue(candidates.contains(File(localAppData, "Microsoft/WinGet/Links/deja.exe")))
        assertTrue(candidates.contains(File(scoop, "shims/deja.exe")))
    }

    @Test
    fun `candidatePaths falls back to homeDir for scoop shims when USERPROFILE is unset`(@TempDir tempDir: Path) {
        val home = tempDir.resolve("home").toFile()

        val candidates = DejaCli.candidatePaths(
            isWindows = true,
            homeDir = home.absolutePath,
            env = { null },
        )

        assertTrue(candidates.contains(File(home, "scoop/shims/deja.exe")))
    }

    @Test
    fun `candidatePaths excludes windows paths on unix`(@TempDir tempDir: Path) {
        val root = tempDir.toFile()
        val home = File(root, "home")
        val env = mapOf(
            "LOCALAPPDATA" to File(root, "localappdata").absolutePath,
            "SCOOP" to File(root, "scoop").absolutePath,
        )

        val candidates = DejaCli.candidatePaths(
            isWindows = false,
            homeDir = home.absolutePath,
            env = env::get,
        )

        assertTrue(candidates.contains(File(home, ".local/bin/deja")))
        assertTrue(candidates.contains(File("/opt/homebrew/bin/deja")))
        assertTrue(candidates.contains(File("/usr/local/bin/deja")))
        assertFalse(candidates.any { it.name.endsWith(".exe") })
    }

    @Test
    fun `findBinary resolves DEJA_BIN before candidate paths`(@TempDir tempDir: Path) {
        val root = tempDir.toFile()
        val customBin = createExecutable(root, "custom/deja.exe")
        val localAppData = File(root, "localappdata")
        createExecutable(localAppData, "Microsoft/WinGet/Links/deja.exe")

        val env = mapOf(
            "DEJA_BIN" to customBin.absolutePath,
            "LOCALAPPDATA" to localAppData.absolutePath,
        )

        val found = DejaCli.findBinary(
            isWindows = true,
            homeDir = "",
            env = env::get,
            findInPath = { null },
        )

        assertEquals(customBin.absolutePath, found)
    }

    @Test
    fun `findBinary discovers winget portable link on windows`(@TempDir tempDir: Path) {
        val localAppData = tempDir.resolve("localappdata").toFile()
        val wingetBin = createExecutable(localAppData, "Microsoft/WinGet/Links/deja.exe")

        val found = DejaCli.findBinary(
            isWindows = true,
            homeDir = "",
            env = mapOf("LOCALAPPDATA" to localAppData.absolutePath)::get,
            findInPath = { null },
        )

        assertEquals(wingetBin.absolutePath, found)
    }

    @Test
    fun `findBinary discovers scoop shim via SCOOP and USERPROFILE`(@TempDir tempDir: Path) {
        val root = tempDir.toFile()
        val scoop = File(root, "scoop-dir")
        val scoopBin = createExecutable(scoop, "shims/deja.exe")

        val foundFromScoop = DejaCli.findBinary(
            isWindows = true,
            homeDir = "",
            env = mapOf("SCOOP" to scoop.absolutePath)::get,
            findInPath = { null },
        )
        assertEquals(scoopBin.absolutePath, foundFromScoop)

        val userProfile = File(root, "user-profile")
        val profileBin = createExecutable(userProfile, "scoop/shims/deja.exe")

        val foundFromProfile = DejaCli.findBinary(
            isWindows = true,
            homeDir = "",
            env = mapOf("USERPROFILE" to userProfile.absolutePath)::get,
            findInPath = { null },
        )
        assertEquals(profileBin.absolutePath, foundFromProfile)
    }

    @Test
    fun `findBinary falls back to PATH and returns null when missing`(@TempDir tempDir: Path) {
        val pathBin = createExecutable(tempDir.toFile(), "path-bin/deja.exe")

        val found = DejaCli.findBinary(
            isWindows = true,
            homeDir = "",
            env = { null },
            findInPath = { name ->
                assertEquals("deja.exe", name)
                pathBin
            },
        )
        assertEquals(pathBin.absolutePath, found)

        val missing = DejaCli.findBinary(
            isWindows = true,
            homeDir = "",
            env = { null },
            findInPath = { null },
        )
        assertNull(missing)
    }

    @Test
    fun `parseSessions parses hits and sessions wrappers and falls back to message snippet`() {
        val hitsJson = """
            {
              "hits": [
                {
                  "session": {
                    "id": "abcdef1234567890",
                    "harness": "codex",
                    "project": "deja-vu",
                    "title": "Fix windows paths",
                    "updated": "2026-12-08T14:33:06Z"
                  },
                  "snippets": ["Added WinGet and Scoop discovery"]
                },
                {
                  "id": "1122334455667788",
                  "messages": [
                    { "role": "user", "text": "  First   message   snippet  " }
                  ]
                },
                {
                  "title": "missing id should be skipped"
                }
              ]
            }
        """.trimIndent()

        val items = DejaCli.parseSessions(hitsJson)
        assertEquals(2, items.size)

        assertEquals("abcdef1234567890", items[0].id)
        assertEquals("abcdef12", items[0].shortId)
        assertEquals("codex", items[0].harness)
        assertEquals("deja-vu", items[0].project)
        assertEquals("2026-12-08 14:33", items[0].updated)
        assertEquals("Added WinGet and Scoop discovery", items[0].snippet)
        assertEquals(
            "[codex] abcdef12 · deja-vu [2026-12-08 14:33] — Added WinGet and Scoop discovery",
            items[0].displayLabel(),
        )

        assertEquals("1122334455667788", items[1].id)
        assertEquals("agent", items[1].harness)
        assertEquals("112233445566", items[1].title)
        assertEquals("First message snippet", items[1].snippet)
    }

    @Test
    fun `parseSessions handles empty and malformed json`() {
        assertEquals(emptyList<DejaSessionItem>(), DejaCli.parseSessions(""))
        assertEquals(emptyList<DejaSessionItem>(), DejaCli.parseSessions("not-json"))
        assertEquals(emptyList<DejaSessionItem>(), DejaCli.parseSessions("{}"))
    }

    @Test
    fun `formatSessionMarkdown renders session metadata touched files and messages`() {
        val json = """
            {
              "session": {
                "id": "sess-1",
                "harness": "claude",
                "project": "deja-vu",
                "title": "Session Title",
                "updated": "2026-12-08T10:00:00Z",
                "messages": [
                  { "role": "user", "time": "2026-12-08T10:00:01Z", "text": "Hello" },
                  { "role": "assistant", "time": "2026-12-08T10:00:02Z", "text": "Hi there" }
                ]
              },
              "touched": ["DejaCli.kt", "DejaCliTest.kt"]
            }
        """.trimIndent()

        val fallback = DejaSessionItem("f", "f", "agent", "", "Fallback", "", "")
        val md = DejaCli.formatSessionMarkdown(json, fallback)

        assertTrue(md.contains("# Session Title"))
        assertTrue(md.contains("- **Agent:** `claude`"))
        assertTrue(md.contains("- **Files touched (2):** `DejaCli.kt`, `DejaCliTest.kt`"))
        assertTrue(md.contains("### USER (2026-12-08 10:00:01)"))
        assertTrue(md.contains("### ASSISTANT (2026-12-08 10:00:02)"))
        assertEquals("plain text", DejaCli.formatSessionMarkdown("plain text", fallback))
    }

    @Test
    fun `stripAnsi removes escape codes`() {
        assertEquals("ok ready", DejaCli.stripAnsi(" \u001B[32mok\u001B[0m ready "))
    }

    private fun shell(script: String): Process = ProcessBuilder("/bin/sh", "-c", script).start()

    @Test
    @DisabledOnOs(OS.WINDOWS)
    fun `runWithStdin passes the input and returns both streams`() {
        val result = DejaCli.runWithStdin(shell("cat; echo oops >&2; exit 3"), "{\"cwd\":\"/tmp\"}", 5_000)

        assertEquals(DejaRunResult(3, "{\"cwd\":\"/tmp\"}", "oops\n"), result)
    }

    @Test
    @DisabledOnOs(OS.WINDOWS)
    fun `runWithStdin does not deadlock when stderr fills its pipe`() {
        val script = "cat >/dev/null; head -c 1000000 /dev/zero | tr '\\0' x >&2; echo done"

        val result = assertTimeoutPreemptively(Duration.ofSeconds(20), ThrowingSupplier {
            DejaCli.runWithStdin(shell(script), "{}", 10_000)
        })

        assertEquals("done\n", result?.stdout)
        assertEquals(1_000_000, result?.stderr?.length)
    }

    @Test
    @DisabledOnOs(OS.WINDOWS)
    fun `runWithStdin kills a process that outlives the timeout`() {
        val process = shell("exec sleep 60")

        val result = assertTimeoutPreemptively(Duration.ofSeconds(20), ThrowingSupplier {
            DejaCli.runWithStdin(process, "{}", 200)
        })

        assertNull(result)
        assertTrue(process.waitFor(5, TimeUnit.SECONDS))
    }

    @Test
    @DisabledOnOs(OS.WINDOWS)
    fun `runWithStdin returns the result of a process that ignores its input`() {
        val result = DejaCli.runWithStdin(shell("exec <&-; echo ok"), "x".repeat(1_000_000), 5_000)

        assertEquals(DejaRunResult(0, "ok\n", ""), result)
    }
}
