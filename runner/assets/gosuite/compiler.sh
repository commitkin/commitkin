#!/bin/sh
# Go's -toolexec calls this for each tool. Only a failed compiler invocation
# supplies source diagnostics for downstream build evidence.
case "$1" in
  */compile)
    log="$COMMITKIN_COMPILER_DIR/$$"
    "$@" >"$log" 2>&1
    status=$?
    cat "$log"
    if [ "$status" != 0 ] && [ "$TOOLEXEC_IMPORTPATH" = "$COMMITKIN_BUILD_ID" ]; then cat "$log" >>"$COMMITKIN_COMPILER_DIR/diagnostics"; fi
    rm -f "$log"
    exit "$status"
    ;;
  *) exec "$@" ;;
esac
