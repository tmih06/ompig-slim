# Incident INC-1977

Service: batch image renderer

Impact: internal workers delayed for 40 minutes.

Postmortem root cause: disk pressure on the renderer cache volume.

This incident was not customer-facing because the upload queue absorbed the delay.
