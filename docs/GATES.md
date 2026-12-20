# Gates between offshoot and production

The devnet proves the protocol and the data path. It does not prove admission. This page lists every check the public coordinator (`dccc9ee0`, 2026-10-06) applies before it routes text to a provider, what the devnet does about each, and what a real non-Apple deployment would need.

The devnet coordinator runs with one relaxed setting, `EIGENINFERENCE_MIN_TRUST=none`. Its source is unmodified.

## Claims the devnet attester asserts

These are self-asserted by `attest.Devnet()`. They are true of no Windows machine today, which is why that attester refuses every coordinator that is not on loopback.

| Claim on the wire | What the coordinator does with it | What a real attester needs |
|---|---|---|
| `backend: "mlx-swift"` | Only this backend is routable, and an empty runtime manifest passes it | A backend name for non-Apple runtimes that the coordinator recognises, with its own runtime manifest |
| `privacy_capabilities.text_backend_inprocess` | Required true for private text | offshoot runs the engine as a separate process. Either the engine moves in-process or the policy accepts an attested local engine |
| `privacy_capabilities.text_proxy_disabled` | Required true | A measured configuration with no proxy path |
| `privacy_capabilities.sip_enabled` and challenge `sip_enabled` | Required true; set only by a passing challenge | Windows has no System Integrity Protection. The nearest controls are HVCI and a locked-down code integrity policy, and the coordinator would need to accept evidence of them |
| challenge `secure_boot_enabled` | Required true | Windows Secure Boot state, backed by TPM measurements and a quote the coordinator can verify |
| `privacy_capabilities.anti_debug_enabled` | Required true | A process that cannot be debugged or have its memory read by the machine's administrator. Standard Windows does not give this to an ordinary process |
| `privacy_capabilities.core_dumps_disabled` | Required true | Crash dumps disabled and attested |
| `privacy_capabilities.env_scrubbed` | Required true | An attested launch environment |
| challenge `signature` | For a provider with no attestation blob, only checked for being non-empty | A signature from a hardware-held key, with a chain the coordinator verifies |

The hardest row is memory privacy from the machine's owner. Darkbloom's privacy claim rests on macOS refusing to let the owner inspect the provider process. A Windows tier needs its own answer to that, or a narrower promise, such as serving only the owner's own requests.

## Checks the devnet satisfies honestly

| Check | How |
|---|---|
| Valid 32-byte X25519 `public_key` | Generated at start |
| `encrypted_response_chunks: true` and sealed chunks carrying the registered key | Every chunk is sealed; a plaintext chunk would mark the provider untrusted |
| Challenge answered within 30 seconds, nonce echoed | Answered on receipt |
| Heartbeat fresher than 90 seconds | Sent every 5 seconds |
| Model present in the catalog | The harness registers it through the admin API |
| `hardware.memory_gb` at least the model's minimum | Reported from configuration |

## What production adds beyond this snapshot

Read from upstream documentation at `4510163c` (2026-12-17). The code is private, so none of this is exercised here.

- **App Attest is the only authorisation path.** `docs/architecture/security/provider-trust.md:5`. A provider without it has no fallback, including for the owner's own requests (`docs/reports/security/2026-09-15-app-attest-self-route-enforcement.md`).
- **Code attestation is enforced.** The live `/v1/stats` endpoint reported `code_attestation_enforced: true` on 2026-12-20. The devnet leaves it off.
- **Account linking.** A provider serves its owner's self-route requests only when linked to the owner's account. The devnet has no way to mint that link, so it tests public routing only.
- **Newer protocol fields.** The December protocol reference lists fields this snapshot does not have. offshoot ignores unknown inbound keys and sends none of the newer ones.

## Shortest path to a real deployment

1. A coordinator operator defines a non-Apple trust tier and says which requests it may serve. Owner-only requests are the tier with the weakest privacy requirement.
2. An `attest.Attester` for Windows backs each row of the first table with TPM-rooted evidence, and the coordinator learns to verify it.
3. The loopback rule in the devnet attester stays. The new attester carries its own rule for which coordinators it may be presented to.
