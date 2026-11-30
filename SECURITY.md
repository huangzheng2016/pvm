---
name: pvm-security
description: Review pvm's host, guest, image, credential, and network security boundaries, and verify the configuration of a running VM.
---

# pvm security: boundaries and verification

`pvm security` prints this guide. pvm provides local QEMU development VMs and configurable network routing. It does not guarantee anonymity, an undetectable VM, a new third-party application identity, or any service's account or risk-control outcome.

## Threat model

The host user, host OS, pvm daemon, QEMU, guest kernel, gateway, image publishers, and selected exit provider are trusted components. Host administrators can read VM disks, memory and credentials. A compromised gateway or exit can observe network destinations and unencrypted traffic; application TLS remains necessary.

VMs in one cluster share a gateway and a layer-2 network. The gateway validates configured source IP/MAC pairs, but these are not cryptographic identities or per-port source bindings. A guest administrator can imitate another registered VM's pair. Do not mix mutually untrusted guests or rely on these checks to contain a hostile guest with root access. Use separate host environments and independently controlled networks for that threat model.

## Host and guest privileges

The host `pvm` binary exposes the complete pvm control plane and acts with the host user's filesystem and process permissions. It can manage all local VMs, cluster routes, host-path mounts, exit registrations, and stored credentials. Access to the host account or pvm data directory is therefore not limited to one guest. On Windows, the daemon uses loopback TCP instead of a Unix socket and requires the bearer token in `~/.pvm/run/admin.token` for every API except `/v1/health`; this token is a local control-plane credential and must remain private.

The Linux guest uses a separate binary with only `agent`, `map`, and `skill`. It has no host lifecycle, route, mount, exit, or `security` commands. Every local guest user can use `map`; requests carry no VM name. The daemon derives the VM identity from that guest's virtio-serial channel and limits list, add, and remove operations to maps owned by that VM. These maps still create host loopback listeners into the current VM.

Each VM also has a `pvm.stream` virtio-serial port for display, measurement and TCP port-map streams. Only the host daemon opens streams on it, by naming a target from a fixed allowlist in the guest agent (`novnc`, `xpra:<uid>`, clipboard targets, `tcp:<port>` to guest loopback); the guest cannot open a stream, connect to host addresses, or reach the network through it, so the VM's egress path and kill-switch are unchanged. TCP port maps carried over `pvm.stream` reach only `127.0.0.1:<port>` inside that VM and consume no gateway slirp socket. The daemon exposes these streams only through its own authenticated API.

`pvm dashboard` opens a separate loopback HTTP listener that serves only `GET`: a single-file HTML page and a redacted `/api/snapshot` guarded by a random 128-bit token carried in the URL fragment (sent as a Bearer header). It rejects non-loopback `Host` headers (DNS rebinding), sets a strict `default-src 'none'` CSP, and exposes no mutation endpoints.

`pvm app` runs an Xpra server as the VM user, listening only on a unix socket in its runtime directory with a per-VM password; the host client reaches it through a daemon loopback listener over `pvm.stream`. Window titles end in the VM name, so a VM window cannot pass as a host window by its title. Clipboard and file transfer are off by default and set per VM with `pvm app config`:

- The Xpra client sends the host clipboard even while none of its windows has focus, so pvm never lets Xpra carry host content into the VM. Host content goes in only through pvm's bridge, only when one of the VM's windows is in front, and never content marked `ExcludeClipboardContentFromMonitorProcessing` by password managers. The daemon refuses clipboard streams unless the VM's policy allows them.
- With drops on, files dropped on a VM window upload into the VM and are never opened there; a file the VM sends to the host needs the user's confirmation in a host dialog. With drops off, the client refuses file transfer in both directions.

This reduced command surface is not an OS privilege sandbox. The guest agent service runs as root and accepts exec requests from the host, so the host retains full control of the guest. `pvm security` is a host command and is intentionally absent from the guest binary.

## Shared files and cache consistency

New user VMs default to a private read-write `/share` backed by their own VM directory. `--share none` disables that export; `--share global` explicitly uses the common pvm share directory. Existing VMs retain their original share mode; an upgrade does not silently move user files. A clone receives an empty private share; host share contents are not copied with its disk. Bake and gateway VMs export no default host share. Extra mounts use `security_model=none` and `access=any`, with the guest uid aligned to the host uid, and expose host files with the host user's privileges. Global shares and shared extra mounts can transmit secrets, executable code, and identifiers between VMs. `pvm mount --read-only` enforces a read-only QEMU backend as well as the guest mount option; adding or removing one requires a stopped VM. Both `pvm mount` and `pvm workspace` refuse the host home directory, a filesystem root, pvm's data directory, and folders containing known credential files or directories (`.ssh`, `.aws`, `.gitconfig`, `.npmrc`, `.env` files other than template suffixes, `*.pem`/`*.p12`/`*.pfx`, SSH private key names); `pvm mount --allow-sensitive` explicitly overrides this check with a warning. Neither a separate disk nor a fresh hostname makes shared content safe, and read-write shares still let the guest modify `.git/hooks` and `.git/config`. Mount only data that the guest is allowed to read and change; do not place host SSH keys, git configuration, credentials, or personal files in shared directories.

The `coherent` mount profile uses `cache=none` and preserves the bidirectional-visibility baseline for files actively read and written on both sides. It does not provide multi-writer transaction consistency.

With `readahead`, if the host rewrites or replaces a file while an old guest file descriptor remains open, even a newly opened guest descriptor can see old contents until the old descriptor is closed. Do not use this profile when that visibility delay is unacceptable.

## Network policy and its limits

- With an exit selected, unmatched IPv4 traffic is intended to use that tunnel. A failed tunnel must leave that traffic offline rather than switch it to direct egress. A successful WireGuard handshake alone does not prove DNS, TCP, UDP, or ICMP forwarding works.
- Explicit `direct`, `internal`, and bypass rules are exceptions. They may send traffic and DNS through the host uplink even when the VM has a default exit. Inspect the complete rule set before treating a VM as exit-only.
- Direct egress — both L3-forwarded direct VMs and fake-ip TCP/UDP/ICMP relays on direct rules — drops private (RFC1918), loopback, link-local, CGNAT, benchmark and multicast/reserved destinations, including slirp host loopback (`10.0.2.2`), unless an explicit `internal` domain rule or `direct --cidr` rule permits them. Plain direct-domain rules that resolve to private addresses do not implicitly allow LAN access.
- `pvm route pause` places VMs in the nft `paused4` set and blocks relay dials, cutting external egress while preserving cluster-local links and host port maps. `pvm route require-check` additionally requires a passing `pvm-check/1` report and a 90-second root-owned lease file (`/run/pvm/grants.json`) on the gateway; unverified VMs sit in `unverified4` and lease expiry removes access and flushes conntrack.
- Mihomo exits (`pvm exit import`) run as an independent GPL-3.0 process inside the gateway VM under a locked-down systemd unit (`DynamicUser=yes`, `ProtectSystem=strict`, `NoNewPrivileges=yes`) with a root-only config (`/etc/pvm/mihomo/<name>.yaml`, `0600`) and a loopback-only SOCKS5 listener. Subscription credentials are stored `0600` on the host and pushed only to the gateway, never into dev VMs. If the Mihomo listener is unreachable or the exit violates its `--ip-mode` drift baseline (or resolves to mainland China), `MarkForExit` fails closed and live relay connections are reset.
- SFTP-backed workspaces (native Windows reverse sshfs) reject guest writes to `.git`, `.hg`, `.jj` and `.sl` path components; 9p read-write shares cannot filter per-path on the host, so guests with a read-write 9p share can still modify `.git/hooks` and `.git/config`.
- Default-exit domains resolve through the exit to real IPv4 addresses. Explicit proxy-domain rules use fake-IP mappings. Supported exit DNS queries must not silently fall back to the host resolver.
- The managed cluster is IPv4-only, drops forwarded IPv6, and suppresses AAAA answers on fake-ip, direct and internal DNS paths. Exported standard WireGuard client configurations cover IPv4 only; the client must separately disable or contain IPv6.
- Domain rules affect only resolution through the gateway DNS. Applications with hardcoded DoH can bypass those rules. Blocking known public DoH/DoQ resolver addresses cannot block every encrypted DNS service, and custom HTTPS resolvers may still be reachable through the selected route. pvm does not decrypt HTTPS to classify it.
- Loopback host port maps are accessible to other processes running on the host.
- The desktop session has no separate XFCE login and screen locking is disabled; the VNC password is carried in the noVNC URL fragment, so it is omitted from the HTTP request, but remains a secret in terminal output and browser history. `pvm desktop --public` explicitly exposes the desktop to the network, and anyone who can reach that port can attempt the password. Its HTTP/noVNC connection is not TLS-protected by pvm; use a trusted network or an authenticated encrypted tunnel. Desktop URLs contain secrets and must not be shared.

Routing policy is a security goal with regression coverage, not a proof that every host/kernel/QEMU configuration is leak-free. Test the actual deployment, including tunnel loss, before relying on it for sensitive traffic.

## Images and bake

Base downloads are checked against checksums fetched from the distribution over HTTPS. This detects corrupt or inconsistent downloads; pvm does not independently verify a distribution signing key, and trusts the HTTPS endpoint and host trust store. Golden images additionally contain packages installed from the base image's configured repositories. Bake does not turn an untrusted base image into a trusted one. For independent image signature verification, pass `pvm image fetch --keyring /trusted/distribution.gpg <image>`. This requires `gpgv` and a keyring whose origin and contents you have independently verified; every key in it is trusted. Missing or invalid signatures fail without falling back, including for cached images. No publisher key is downloaded automatically, and signatures do not guarantee image freshness.

The release installer and self-upgrader require `gh attestation verify`, binding the archive to this repository, the release workflow, and the selected tag, in addition to checking `SHA256SUMS`. This trusts GitHub and the authorized workflow; it does not protect against an authorized malicious source change. Downloads without a matching proof are rejected. Installation stages all assets first and retains earlier files unless `pvm upgrade --no-backup` is used, which keeps the previous QEMU runtime only inside the temporary staging directory until activation succeeds and then deletes it without keeping a rollback copy. Binary and runtime switches are separate filesystem operations; the first migration of an existing runtime directory to versioned storage is not a cross-path crash-atomic transaction.

A build VM uses host/slirp egress and may use explicitly configured host proxy environment variables. It does not inherit the final VM's selected exit route. Proxy credentials must not be printed by shell tracing and temporary proxy configuration is removed before a successful image is sealed. Failed builds kept with `--keep-vm` can retain credentials and provisioning logs; treat them as sensitive. Removing a file inside qcow2 is not forensic erasure of all backing blocks.

A successful bake resets SSH host keys, machine-id and cloud-init state and removes the build user. It does not reset arbitrary application enrollment, revoke credentials, or certify every file in the image. Interrupted build VMs can contain sensitive state and are preserved for explicit inspection and removal rather than automatically deleted based on a name prefix.

Golden versions are retained as backing images. Do not edit, replace, or remove a golden image while any VM or snapshot depends on it. A forced guest shutdown must not be treated as successful image sealing.

## Credentials and identity

New VMs use separate management SSH keys under the pvm data directory. Existing VMs retain their original key; those using the original shared pvm key expose a stable public-key correlation identifier inside each guest. Clone uses the source management key only to bootstrap its first identity reset, then replaces that authorized pvm key with its own while preserving independently added keys. It does not automatically copy the host's `~/.ssh` or `~/.gitconfig` into guests. Explicit mounts, files placed in `/share`, SSH options, and commands run by the user can still expose host data. Managed SSH, SCP and gateway hops ignore personal SSH configuration, offer only the pvm key, and disable host-agent use and forwarding. Manually invoked SSH can use different options; review its actual command and environment.

The exit control plane uses HTTPS, a bearer token, and certificate fingerprint pinning; the data plane uses WireGuard. Verify the initial fingerprint through a trusted channel: trust-on-first-use alone does not authenticate the first connection. Prefer `--token-file` with an owner-only regular file to avoid bearer tokens in process arguments and shell history. During upgrades, preserve the existing service unit's token and fingerprint, and investigate a certificate fingerprint mismatch rather than blindly pinning the new value.

Exit certificates, WireGuard keys, API tokens, desktop passwords, and snapshots are secrets. Keep the pvm data directory private, back it up securely, and never publish raw configuration files, `wg` private-key output, or full diagnostic dumps. Existing credentials must not be silently replaced when unreadable or inconsistent; investigate and restore the expected files.

WARP registration stores the private key and device token in `~/.pvm/exits/<name>.json` with mode `0600`. Only the referenced exit's WireGuard data-plane parameters are pushed to the managed gateway; the Cloudflare API token is not. If registration fails and remote rollback also fails, pvm preserves recovery credentials in a mode-`0600` `~/.pvm/exits/<name>.warp-pending` file and refuses to register that name again until the device is restored or revoked. Treat both files as secrets and follow the recovery instruction instead of deleting the pending state or reusing the name.

Each exported standard WireGuard client profile and its QR code contain a private key. Use a separate profile for each device and never share one profile across devices. Treat the exported file, terminal scrollback, and QR code as secrets.

A fresh VM initializes OS machine identifiers. Clone preserves the source's effective default exit before any boot and regenerates its hostname, machine-id, management key, and SSH host keys on first boot, but copies user files and may preserve application-specific identifiers such as an AI client's random userID, tokens, browser profiles, and cache state. A snapshot restores the same identity and secrets. To avoid copying an existing client enrollment, create a fresh VM or clone before installing the client, then use the application's supported enrollment and credential-management process. Do not assume clone or a MAC/hostname change provides a new application identity. pvm cannot prevent account correlation through OAuth, billing, IP reputation, shared files, or application telemetry.

Timezone and locale are convenience settings, not evidence of geography or anonymity. Keep application configuration consistent with its supported deployment and the service's terms. pvm cannot guarantee a service's trust score, telemetry behavior, paid features, account separation, or ban outcome.

## Local diagnostics and outbound metadata

Automatic host update checks are disabled by default. `update_check: true` in the host config or `PVM_UPDATE_CHECK=1` enables GitHub requests using host egress; GitHub can see that source address. `PVM_NO_UPDATE_CHECK=1` overrides both. Successes and failures are cached for 24 hours. Exit timezone suggestions use local system settings or explicit `exit-agent --timezone`, without contacting an IP geolocation service.

Successful domain-connect requests are not logged by default. The gateway maintains a root-only fake-IP mapping file for explicit `pvm dns ls` inspection; the command's output contains browsing destinations and must remain private. Gateway configuration containing exit credentials is root-only. `pvm audit --privacy` and `pvm doctor` report configuration and permission issues with identifying values withheld; they do not verify a running guest's traffic.

`pvm diag [output.zip] [--offline]` writes an atomic, whitelist-only ZIP containing a manifest, projected host/VM/exit metadata (no raw key files, tokens or host mount sources), bounded tails of daemon and VM console/QEMU logs, and — when the daemon is running — live status and gateway `journalctl` output. Registered tokens, private keys, desktop passwords and exit endpoints are redacted along with URL credentials, PEM blocks, user home paths and public IPv4 addresses; private and documentation ranges remain readable for routing diagnosis. Review any diagnostic bundle before sharing it. Daemon logs rotate at 8 MiB (two rotated generations) and redact log messages on write; VM `console.log` (8 MiB) and `console.log.qemu` (2 MiB) rotate before each QEMU start (one rotated generation).

The VPS exit blocks private, link-local, metadata, multicast and local-host destinations by default across its managed data paths, except its own tunnel probe/control services. `--domain-allow-cidr` explicitly permits matching destinations across those paths, so use narrow entries. Local interface addresses are captured at exit startup; restart the exit after changing its interface addresses. These controls do not isolate mutually hostile peers from all VPS administration risks.

## Verify a running environment

Use mock names below with the actual deployment's names. Keep real addresses, hostnames, tokens and command output private.

```bash
pvm daemon status
pvm list
pvm route ls
pvm exit ls
pvm mount ls dev1
pvm audit dev1
pvm audit dev1 --privacy
pvm doctor
pvm route explain dev1 example.com
pvm exit test my-exit
```

Check the route's default, per-VM override, explicit domain/CIDR exceptions, registered exit, and mount source paths. `pvm audit` checks several network protocols, but is a point-in-time test and does not simulate all outages. WARP testing has narrower coverage than a pvm VPS exit.

For an offline guest, `pvm exec dev1 <cmd...>` uses the agent channel and requires no guest networking. Readiness states differ: a running QEMU process is not proof that cloud-init, SSH, the exec agent, or the cluster gateway is ready.

For tunnel-loss testing, use a disposable environment and an exit you control. Observe IPv4 traffic and DNS at the host uplink while the exit is unreachable; check that exit-bound flows fail and no direct fallback occurs. Test IPv6, non-A/AAAA DNS, hardcoded resolver requests, split rules, and long-lived connections. Do not stop a shared production exit as an audit shortcut. Restore the exit rather than switching a sensitive VM to `direct`.

Review guest enrollment and secrets before sharing a clone or snapshot. Review `/share` and every extra mount before running untrusted code. Keep QEMU, base images, guest packages, and pvm current; rebuild golden images to update future VMs, and update existing guests separately.
