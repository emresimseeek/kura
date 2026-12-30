### Fixed

- `/settings/api-keys?of=<agent>` waits until agents finish loading or refreshing before allowing a key to be created, and shows an error with retry instead of falling back to You when members fail to load.
