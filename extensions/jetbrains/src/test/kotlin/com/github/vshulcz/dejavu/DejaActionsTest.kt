package com.github.vshulcz.dejavu

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Test
import java.nio.file.Path

class DejaActionsTest {
    @Test
    fun `show keeps the harness for colliding IDs`() {
        assertEquals(listOf("show", "same", "--harness", "codex"), showArgs("same", "codex"))
        assertEquals(listOf("show", "same"), showArgs("same", "agent"))
        assertEquals(listOf("show", "same"), showArgs("same", ""))
    }

    @Test
    fun `blame resolves files under a filesystem root`() {
        val root = Path.of("").toAbsolutePath().root
        assertEquals("src/file.kt", relativeBlamePath(root, root.resolve("src/file.kt")))
    }

    @Test
    fun `blame normalizes both paths and rejects siblings`() {
        val base = Path.of("project/tmp/..")
        assertEquals("src/file.kt", relativeBlamePath(base, Path.of("project/./src/file.kt")))
        assertNull(relativeBlamePath(base, Path.of("project-other/file.kt")))
        assertNull(relativeBlamePath(base, Path.of("project/../outside.kt")))
    }
}
