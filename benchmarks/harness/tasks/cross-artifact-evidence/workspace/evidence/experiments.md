# Edge experiments

`edge-router v2.4.1` enables `strict_sni` for a 5% rollout. Older mobile
clients omit SNI during the first handshake and are rejected when strict
SNI is enabled. The previous production release was `v2.4.0`.
