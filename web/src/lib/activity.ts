let activeCount = 0;
const listeners = new Set<() => void>();

function emit() {
  for (const listener of listeners) listener();
}

export function subscribeActivity(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function getActiveCount() {
  return activeCount;
}

/**
 * Counts a non-mutation foreground promise toward the top activity bar until it settles.
 * Returns the original promise synchronously without adding a microtask hop.
 */
export function trackActivity<T>(promise: Promise<T>): Promise<T> {
  activeCount += 1;
  if (activeCount === 1) emit();
  let done = false;
  const finish = () => {
    if (done) return;
    done = true;
    activeCount -= 1;
    if (activeCount === 0) emit();
  };
  promise.then(finish, finish);
  return promise;
}
