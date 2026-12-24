---
name: embermesh
description: >-
  Monitor and control EmberMesh P2P AI subscription quota sharing: inspect whether
  requests are consuming local quota or a remote peer's quota, view 5h/weekly
  remaining percentages across devices, open the live EmberMesh side-pane dashboard,
  switch routing nodes/strategies, or lock/kill external lending.
---

# EmberMesh Quota Mesh Skill

Use the bundled `embermesh_mesh` MCP tools whenever the user asks about:
- Whether they are currently consuming local quota or another machine's quota
- Remaining 5-hour / weekly AI quotas across EmberMesh nodes
- Opening the live EmberMesh dashboard in the side pane
- Switching routing mode (`manual`, `failover`, `smart_burn`) or target node
- Locking local lending or killing active external borrowers

## Tools

1. `embermesh_dashboard`: Fetches the live snapshot and opens the interactive EmberMesh UI panel (also launchable from the side pane "+" menu or left sidebar).
2. `embermesh_switch_route`: Switches routing mode (`manual`, `failover`, `smart_burn`) and/or target node (`self` or peer hostname/node_id).
3. `embermesh_set_lending`: Updates local lending policy (`locked`, `shared_with_reserve`, `expiring_only`) or disconnects active borrowers (`kill_borrowed: true`).
