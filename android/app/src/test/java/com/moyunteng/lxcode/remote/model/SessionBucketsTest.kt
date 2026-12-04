package com.moyunteng.lxcode.remote.model

import com.moyunteng.lxcode.remote.net.RealBackend
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.LocalDate
import java.time.ZoneId

class SessionBucketsTest {

    @Test
    fun `sessionTimeBucket maps timestamps into today yesterday week and earlier`() {
        val zone = ZoneId.systemDefault()
        val now = LocalDate.of(2026, 12, 4).atTime(15, 0).atZone(zone).toInstant().toEpochMilli()
        val today = LocalDate.of(2026, 12, 4).atTime(9, 30).atZone(zone).toInstant().toEpochMilli()
        val yesterday = LocalDate.of(2026, 12, 3).atTime(21, 0).atZone(zone).toInstant().toEpochMilli()
        val thisWeek = LocalDate.of(2026, 11, 30).atTime(12, 0).atZone(zone).toInstant().toEpochMilli()
        val earlier = LocalDate.of(2026, 11, 20).atTime(8, 0).atZone(zone).toInstant().toEpochMilli()

        assertEquals(SessionTimeBucket.Today, sessionTimeBucket(today, nowMs = now))
        assertEquals(SessionTimeBucket.Yesterday, sessionTimeBucket(yesterday, nowMs = now))
        assertEquals(SessionTimeBucket.Week, sessionTimeBucket(thisWeek, nowMs = now))
        assertEquals(SessionTimeBucket.Earlier, sessionTimeBucket(earlier, nowMs = now))
    }

    @Test
    fun `sessionTimeBucket falls back cleanly to relative label when epoch is zero`() {
        assertEquals(SessionTimeBucket.Today, sessionTimeBucket(0L, "3 分钟前"))
        assertEquals(SessionTimeBucket.Yesterday, sessionTimeBucket(0L, "昨天"))
        assertEquals(SessionTimeBucket.Week, sessionTimeBucket(0L, "3 天前"))
        assertEquals(SessionTimeBucket.Earlier, sessionTimeBucket(0L, "2 周前"))
    }

    @Test
    fun `parseIsoEpochMs parses RFC3339 and local datetime formats`() {
        val rfc = RealBackend.parseIsoEpochMs("2026-12-04T06:00:00Z")
        val local = RealBackend.parseIsoEpochMs("2026-12-04 14:00:00")
        assertTrue(rfc > 0L)
        assertTrue(local > 0L)
        assertEquals(0L, RealBackend.parseIsoEpochMs(""))
    }
}
