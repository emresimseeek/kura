package jobs

// RunWithoutLock lets TestOverTime drive the loops on PostgreSQL inside
// synctest, where a dedicated socket reader would keep the fake clock stopped.
var RunWithoutLock = runAll
