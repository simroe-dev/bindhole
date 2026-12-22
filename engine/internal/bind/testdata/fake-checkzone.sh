#!/bin/sh
# Stands in for named-checkzone in the tests and in `make dev-engine`. It finds
# every zone good, unless its file contains "reject me" or "warn me".
if [ "$#" != 6 ] || [ "$1 $2 $3 $4" != "-k fail -i local" ]; then
    echo "usage: named-checkzone -k fail -i local zone file" >&2
    exit 1
fi
zone=$5
file=$6
if line=$(grep -n "reject me" "$file"); then
    echo "dns_rdata_fromtext: $file:${line%%:*}: near 'reject me': syntax error"
    echo "zone $zone/IN: loading from master file $file failed: syntax error"
    echo "zone $zone/IN: not loaded due to errors."
    exit 1
fi
if grep -q "warn me" "$file"; then
    echo "zone $zone/IN: $zone/MX 'mail.$zone' has no address records (A or AAAA)"
fi
echo "zone $zone/IN: loaded serial 1"
echo "OK"
