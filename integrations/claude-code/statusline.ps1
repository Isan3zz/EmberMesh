# Claude Code live statusLine helper for EmberMesh (Windows PowerShell)
$ErrorActionPreference = "SilentlyContinue"
try {
    $d = Invoke-RestMethod -Uri "http://127.0.0.1:17890/_embermesh/status" -TimeoutSec 1
} catch {
    Write-Output "EmberMesh: offline"
    exit 0
}
$ob = $d.outbound
$nr = $ob.next_route
$inFlight = ($ob.in_flight_count -gt 0)
$isSelf = if ($inFlight) { [bool]$ob.active_is_self } else { [bool]$nr.is_self }
$isPartner = if ($inFlight) { [bool]$ob.active_is_partner } else { [bool]$nr.is_partner }
$name = if ($inFlight) { $ob.active_node_name } elseif ($nr.owner_label) { $nr.owner_label } else { $nr.hostname }
$src = if ($isSelf) { "本机额度" } elseif ($isPartner) { "搭子:$name" } else { "远端:$name" }
$live = if ($inFlight) { " [推理中]" } else { "" }
Write-Output ("EmberMesh: {0}{1} | 本机{2}/远端{3}" -f $src, $live, $ob.session_self_count, $ob.session_remote_count)
