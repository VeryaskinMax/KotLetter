package ru.kotletter.android

fun main() {
    for (delay in AppLockPolicy.delays) {
        val session = AppLockPolicy()
        // No persisted authorization, even when arriving through a notification.
        check(!session.enter(10, delay))
        session.authenticated()
        check(session.enter(11, delay))
        session.leave(20)
        check(session.enter(20, delay) == (delay != 0))
        if (delay > 0) {
            session.leave(40)
            check(session.enter(40 + delay * 1000L - 1, delay))
        }
        session.authenticated()
        session.leave(2000)
        session.leave(2005)
        check(!session.enter(2000 + delay * 1000L, delay))
        check(!session.enter(2001 + delay * 1000L, delay))
        session.authenticated()
        session.leave(3000)
        check(!session.enter(2999, delay))
        session.authenticated()
        session.reset()
        check(!session.enter(4000, delay))
    }
    for (bad in listOf(-1, 10, 999999, Int.MAX_VALUE)) check(AppLockPolicy.validDelay(bad) == 0)
    for (sdk in 26..37) {
        check(AppLockPolicy.hideScreenshots(true, false, false, sdk))
        check(AppLockPolicy.hideScreenshots(false, true, true, sdk))
        check(AppLockPolicy.hideScreenshots(false, false, true, sdk) == (sdk < 33))
        check(!AppLockPolicy.hideScreenshots(false, false, false, sdk))
    }
    println("PASS cold start, grace periods, repeated stops, clock rollback, screenshot policy")
}
