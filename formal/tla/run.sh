#!/usr/bin/env bash
# Usage: ./run.sh NAME T DeltaSafe M R Dr Conf PolicyDeadline MaxUnits
set -e
cd "$(dirname "$0")"
JAVA=${JAVA:-$(brew --prefix openjdk 2>/dev/null)/bin/java}
name=$1; shift
cat > "$name.cfg" <<CFG
CONSTANTS T = $1
          DeltaSafe = $2
          M = $3
          R = $4
          Dr = $5
          Conf = $6
          PolicyDeadline = $7
          MaxUnits = $8
          MaxH = $(( $1 + $5 + 1 ))
SPECIFICATION Spec
INVARIANTS TypeOK NoDoublePayout Conservation NoOverClaim PayeeSafe
CFG
"$JAVA" -XX:+UseParallelGC -cp ../tools/tla2tools.jar tlc2.TLC -deadlock -workers 2 -config "$name.cfg" -metadir "states/$name" Channel.tla > "$name.out" 2>&1 || true
grep -E "Model checking completed|is violated|Error:|distinct states found|depth of the complete" "$name.out" | head -6
