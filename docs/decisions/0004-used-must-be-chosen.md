# 4. status.used needs a choice

Status: accepted, 2026-12-09

Policy copied from a cluster with `kubectl get -o yaml` includes `status.used`, which already counts what runs there. Whether the manifests are part of it (an upgrade) or come on top (a first install) changes the answer, and guessing either way can hide a problem. So quotagap exits 2 and asks for `-used running`, `-used new` or `-used ignore` when any quota has `status.used`.
