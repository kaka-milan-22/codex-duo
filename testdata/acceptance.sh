set -eu
[ "$(sh gate.sh 17)" = deny ]
[ "$(sh gate.sh 18)" = allow ]
[ "$(sh gate.sh 19)" = allow ]
echo DUO_TEST_PASS
