# Incident INC-2041

Service: customer API edge

Impact: customers in two regions saw TLS handshake failures for 18 minutes.

Timeline: the edge nodes began rejecting connections at 14:03. The certificate rollover completed at 14:21.

Postmortem root cause: expired TLS certificate on the customer API edge listener.
