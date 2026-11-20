# The seal: exit-IP/city allowlist check and the host-bridge docker network. Sourced by sandbox.
# Needs die/warn/info, $NET, $IMAGE, $HOST_UID/$HOST_GID and the BRIDGE_* / ALLOWED_IPS* settings.

# a.b.c.d -> integer; fails on anything that is not dotted-quad IPv4.
ip4_to_int() {
  local a b c d
  [[ "$1" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]] || return 1
  a=${BASH_REMATCH[1]} b=${BASH_REMATCH[2]} c=${BASH_REMATCH[3]} d=${BASH_REMATCH[4]}
  (( a < 256 && b < 256 && c < 256 && d < 256 )) || return 1
  printf '%d' $(( (a << 24) | (b << 16) | (c << 8) | d ))
}

# Is IP $1 covered by the allowlist entry $2 (an address or an IPv4 CIDR)?
ip_matches() {
  local ip="$1" entry="$2" net bits ipn netn mask
  if [[ "$entry" != */* ]]; then [[ "$ip" == "$entry" ]]; return; fi
  net="${entry%/*}"; bits="${entry#*/}"
  [[ "$bits" =~ ^[0-9]+$ ]] && (( bits <= 32 )) || return 1
  ipn="$(ip4_to_int "$ip")" && netn="$(ip4_to_int "$net")" || return 1
  mask=$(( bits == 0 ? 0 : (0xFFFFFFFF << (32 - bits)) & 0xFFFFFFFF ))
  (( (ipn & mask) == (netn & mask) ))
}

# Fill the allowlist (entry=city, the entry an address or IPv4 CIDR) from the
# environment, else the file. Fails closed: an enabled check with nothing to
# compare against refuses to start.
declare -a allowed_ips=() allowed_cities=()
add_allowed() {
  local ent="$1" k v
  [[ "$ent" == *=* ]] || die "allowed IPs: '$ent' is not in ip=city form"
  k="${ent%%=*}"; v="${ent#*=}"
  k="${k//[[:space:]]/}"
  v="${v#"${v%%[![:space:]]*}"}"; v="${v%"${v##*[![:space:]]}"}"
  [[ -n "$k" && -n "$v" ]] || die "allowed IPs: '$ent' is not in ip=city form"
  allowed_ips+=("$k"); allowed_cities+=("$v")
}
load_allowed_ips() {
  local line f="${ALLOWED_IPS_FILE/#\~/$HOME}" list e
  if [[ -n "$ALLOWED_IPS" ]]; then
    IFS=, read -ra list <<< "$ALLOWED_IPS"
    for e in "${list[@]}"; do [[ -z "${e//[[:space:]]/}" ]] || add_allowed "$e"; done
  elif [[ -f "$f" ]]; then
    while IFS= read -r line || [[ -n "$line" ]]; do
      line="${line%%#*}"
      [[ -z "${line//[[:space:]]/}" ]] || add_allowed "$line"
    done < "$f"
  fi
  [[ ${#allowed_ips[@]} -gt 0 ]] || die "exit-IP check is on but no allowed IPs are configured. Set \$CLAUDE_SANDBOX_ALLOWED_IPS or list one ip=city (IP or IPv4 CIDR) per line in $f (or pass --no-ip-check)."
}

# Ask ip-api.com what address the sandbox network exits from, and where it
# geolocates it. It runs in a throwaway container on the network the sandbox
# will use, so it sees the real path (bridge, egress interface, any VPN on it)
# and not the host's. The free endpoint is HTTP only. Every failure is a
# refusal; so is a city that differs from the one the allowlist expects for
# that IP. On success the timezone of that city becomes the sandbox's TZ; a
# missing or unknown zone is a refusal too.
check_exit_ip() {
  local body ip city tz i
  load_allowed_ips
  body="$(docker run --rm --network "$NET" --cap-drop ALL --security-opt no-new-privileges \
            --user "$HOST_UID:$HOST_GID" "$IMAGE" \
            curl -fsS --max-time 10 'http://ip-api.com/json?fields=status,message,query,city,timezone' 2>&1)" \
    || die "exit-IP check: could not reach ip-api.com from network '$NET': $body"
  [[ "$body" =~ \"status\":\"success\" ]] || die "exit-IP check: ip-api.com did not report success: $body"
  [[ "$body" =~ \"query\":\"([^\"]+)\" ]] || die "exit-IP check: no address in ip-api.com reply: $body"
  ip="${BASH_REMATCH[1]}"
  city=""; [[ "$body" =~ \"city\":\"([^\"]*)\" ]] && city="${BASH_REMATCH[1]}"
  tz="";   [[ "$body" =~ \"timezone\":\"([^\"]*)\" ]] && tz="${BASH_REMATCH[1]}"
  for i in "${!allowed_ips[@]}"; do
    ip_matches "$ip" "${allowed_ips[$i]}" || continue
    if [[ "${city,,}" != "${allowed_cities[$i],,}" ]]; then
      die "exit IP $ip geolocates to '${city:-unknown}', expected '${allowed_cities[$i]}' — refusing to start."
    fi
    exit_ip="$ip"; exit_city="$city"
    # The zone comes from the same reply that just matched the city, and must
    # be a real zone in the image's tzdata. Anything else is a refusal.
    [[ "$tz" =~ ^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)+$ ]] \
      || die "exit-IP check: no usable timezone for '$city' (got '${tz:-none}') — refusing to start."
    docker run --rm --network none --cap-drop ALL --security-opt no-new-privileges \
        --user "$HOST_UID:$HOST_GID" "$IMAGE" test -f "/usr/share/zoneinfo/$tz" \
      || die "exit-IP check: timezone '$tz' for '$city' is not in the image's tzdata — refusing to start."
    exit_tz="$tz"
    info "exit IP $ip is allowed (${allowed_ips[$i]}), city $city, timezone $exit_tz"
    return 0
  done
  die "exit IP $ip (${city:-unknown city}) is not in the allowed list — refusing to start. Check where network '$NET' routes, or the allowlist."
}

ip4_int() {
  local IFS=. a b c d
  read -r a b c d <<<"$1"
  echo $(( (a << 24) | (b << 16) | (c << 8) | d ))
}
int_ip4() { printf '%d.%d.%d.%d' $(( $1 >> 24 )) $(( ($1 >> 16) & 255 )) $(( ($1 >> 8) & 255 )) $(( $1 & 255 )); }

# Print "<network>/<prefix> <address>" for every global IPv4 address on $BRIDGE.
# The network address is computed here because docker wants a proper CIDR, not
# an interface address with host bits set.
bridge_ipv4() {
  local cidr ip prefix mask n
  while read -r cidr; do
    [[ "$cidr" =~ ^([0-9.]+)/([0-9]+)$ ]] || continue
    ip="${BASH_REMATCH[1]}" prefix="${BASH_REMATCH[2]}"
    (( prefix >= 1 && prefix <= 30 )) || continue
    mask=$(( (0xFFFFFFFF << (32 - prefix)) & 0xFFFFFFFF ))
    n=$(( $(ip4_int "$ip") & mask ))
    echo "$(int_ip4 "$n")/$prefix $ip"
  done < <(ip -4 -o addr show dev "$BRIDGE" scope global 2>/dev/null | awk '{print $4}')
}

# True if address $1 lies inside CIDR $2.
ip4_in() {
  local prefix=${2#*/} mask
  mask=$(( (0xFFFFFFFF << (32 - prefix)) & 0xFFFFFFFF ))
  (( ($(ip4_int "$1") & mask) == ($(ip4_int "${2%/*}") & mask) ))
}

# Attach to an existing host bridge through a docker network that does not
# masquerade: the bridge owns routing to its egress interface. The network
# adopts the bridge's own IPv4 subnet and address (as gateway), so whatever
# polices the bridge by source address (e.g. kudzu's seal) sees addresses it
# expects. CLAUDE_SANDBOX_BRIDGE_SUBNET overrides the subnet.
ensure_bridge_net() {
  local have want="" gw=""
  [[ "$BRIDGE" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$ ]] || die "not a usable bridge interface name: $BRIDGE"
  [[ -d "/sys/class/net/$BRIDGE/bridge" ]] || \
    die "no bridge interface '$BRIDGE' on this host. Create it (with an egress interface), pick another with --bridge, or use --no-bridge / --net."
  local -a addrs=()
  mapfile -t addrs < <(bridge_ipv4)
  local line pick=""
  if [[ -n "$BRIDGE_SUBNET" ]]; then
    want="$BRIDGE_SUBNET"
    for line in ${addrs[@]+"${addrs[@]}"}; do ip4_in "${line##* }" "$want" && gw="${line##* }"; done
  elif [[ ${#addrs[@]} -eq 1 ]]; then
    pick="${addrs[0]}"
  elif [[ ${#addrs[@]} -gt 1 ]]; then
    # Several addresses: only the IP range, if given, says which one is meant.
    if [[ -n "$BRIDGE_IP_RANGE" ]]; then
      for line in "${addrs[@]}"; do ip4_in "${BRIDGE_IP_RANGE%/*}" "${line%% *}" && pick="$line"; done
    fi
    [[ -n "$pick" ]] || die "bridge '$BRIDGE' has several IPv4 addresses (${addrs[*]}); say which subnet to use with CLAUDE_SANDBOX_BRIDGE_SUBNET, or remove a stale address (ip addr del ... dev $BRIDGE)."
  fi
  if [[ -n "$pick" ]]; then want="${pick%% *}"; gw="${pick##* }"; fi
  if have="$(docker network inspect -f '{{index .Options "com.docker.network.bridge.name"}}' "$NET" 2>/dev/null)"; then
    [[ "$have" == "$BRIDGE" ]] || die "docker network '$NET' exists but is bound to '${have:-a default docker bridge}', not '$BRIDGE'"
    if [[ -n "$BRIDGE_GATEWAY_MODE" ]]; then
      have="$(docker network inspect -f '{{index .Options "com.docker.network.bridge.gateway_mode_ipv4"}}' "$NET" 2>/dev/null)"
      [[ "$have" == "$BRIDGE_GATEWAY_MODE" ]] || \
        die "docker network '$NET' has gateway_mode_ipv4='${have:-unset}', not '$BRIDGE_GATEWAY_MODE'. Docker would drop replies routed in from the bridge's egress. Recreate it with: docker network rm $NET"
    fi
    if [[ -n "$want" ]]; then
      have="$(docker network inspect -f '{{range .IPAM.Config}}{{.Subnet}} {{end}}' "$NET" 2>/dev/null)"
      [[ " $have" == *" $want "* ]] || \
        die "docker network '$NET' uses subnet ${have:-?}, but bridge '$BRIDGE' is ${want}. Containers would get addresses the bridge does not expect (and a source-pinning firewall would drop them). Fix it with: docker network rm $NET"
    fi
    return 0
  fi
  local -a sub=()
  [[ -z "$want" ]] || sub=(--subnet "$want")
  [[ -z "$gw" ]] || sub+=(--gateway "$gw")
  [[ -z "$BRIDGE_IP_RANGE" ]] || sub+=(--ip-range "$BRIDGE_IP_RANGE")
  info "creating docker network $NET on bridge $BRIDGE${want:+ (subnet $want${gw:+, gateway $gw})}"
  docker network create -d bridge \
    -o "com.docker.network.bridge.name=$BRIDGE" \
    -o com.docker.network.bridge.enable_ip_masquerade=false \
    ${BRIDGE_GATEWAY_MODE:+-o "com.docker.network.bridge.gateway_mode_ipv4=$BRIDGE_GATEWAY_MODE"} \
    ${sub[@]+"${sub[@]}"} "$NET" >/dev/null \
    || die "could not create docker network $NET on $BRIDGE"
}
