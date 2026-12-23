#!/bin/sh
# Restarts failed Debezium connector tasks every minute. onlyFailed leaves healthy ones alone.
URL=${CONNECT_URL:-http://connect:8083}
while true; do
    sleep 60
    curl -fs -m 20 "$URL/connectors?expand=status" 2>/dev/null | grep -q '"state":"FAILED"' || continue
    for name in $(curl -fs -m 20 "$URL/connectors" | tr -d '[]"' | tr ',' ' '); do
        curl -s -m 20 -o /dev/null -X POST "$URL/connectors/$name/restart?includeTasks=true&onlyFailed=true"
    done
    echo "$(date -u +%FT%TZ) failed connector tasks found, restart requested"
done
