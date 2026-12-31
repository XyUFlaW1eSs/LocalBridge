# Clash Verge Single-Subscription Override & ProcBridge Guide

This guide documents how to pair Clash Verge Rev's single-subscription JavaScript override with **ProcBridge** so you can disable TUN mode (zero gaming latency overhead) while routing selected processes and URLs across Airport A (default) and Airport B (preferred node -> load-balance -> Airport A fallback).

## Dual-Port Synergy

| Clash Verge Inbound Port | Purpose | ProcBridge Upstream ID |
| :--- | :--- | :--- |
| `127.0.0.1:39132` (`mixed-port`) | Standard Clash Rule routing (Airport A default + custom URL rules to Airport B / Direct) | `clash_rule` |
| `127.0.0.1:39133` (`listeners`: `procbridge-airport-b`) | Dedicated Airport B 3-tier fallback chain (`B-指定优先` -> `B-负载均衡` -> `Proxies`) | `clash_airport_b` |

## 3-Tier Fallback Chain

When `USER_CONFIG.airportB.url` is set to your Airport B subscription link:
1. **`B-指定优先` (`url-test`)**: Selects the best node matching `preferredNodeRegex` (excluding info nodes via `excludeInfoRegex`).
2. **`B-负载均衡` (`load-balance`)**: Distributes traffic across remaining healthy Airport B nodes (`consistent-hashing` recommended for web/API sessions; `round-robin` for bulk downloads).
3. **`Proxies` (Airport A)**: Automatic fallback if all Airport B nodes are unreachable.

If `USER_CONFIG.airportB.url` is still the default placeholder, the script safely skips `proxy-providers` injection and points `B-专属分流` to `Proxies` so Clash Verge reloads cleanly without errors.

## Rule Precedence Order

1. `customRules.rawPrepend` (raw Mihomo rules, e.g. `IP-CIDR,...`)
2. `customRules.toDirect` (`DIRECT`)
3. `customRules.toReject` (`REJECT`)
4. `IN-NAME,procbridge-airport-b,B-专属分流` (Port `39133` forced Airport B traffic)
5. `customRules.toAirportB` (`B-专属分流`)
6. `customRules.toAirportA` (`Proxies`)
7. Original subscription rules (preserved intact across subscription auto-updates)
