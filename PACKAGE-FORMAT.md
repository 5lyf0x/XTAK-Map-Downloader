# XTAK VEIL map package v1

The root folder name is `XTAK-VEIL-MAPS`. ZIP exports use that single top-level
folder; folder/USB and Android MTP exports create it beneath the selected destination
(or reuse the selected folder if it is already named XTAK-VEIL-MAPS). Region
folders use sanitized region display names; map files use sanitized source names
plus `.mbtiles`. Names are collision-checked within each region.

Root `manifest.json` contains `version: 1`, `type: "XTAK-VEIL-MAPS"`, `created`
(UTC ISO timestamp), and `regions` array. Each region includes `id`, `name`, and
`maps`. Region `manifest.json` repeats the corresponding region record. Each map
record includes `id`, `region_id`, `source_id`, `name`, `file`, `format`, `scheme`,
`tile_size`, `bounds`, `min_zoom`, `max_zoom`, `tile_count`, `status`, `attribution`,
`created`, `size`, `sha256`. Bounds use the MBTiles west,south,east,north string
and may be absent/empty in existing imported MBTiles. `status` is `complete` or
`partial`. The `file` field is a basename relative to the region folder. No
provider endpoint or credentials are included in the manifest. The root
`SHA256SUMS` uses SHA-256 and relative map paths.

Read the map database's `metadata` and `tiles` tables with a read-only SQLite
connection. The `scheme` field is authoritative for row conversion. For an XYZ
request, TMS uses stored row `(1<<z)-1-y`; XYZ uses `y` unchanged. Reject unsafe
paths, missing files, unsupported raster metadata, invalid bounds/zoom and
corrupt databases. Only serve verified files and treat a missing tile as a miss.
The Windows downloader produces these packages. VEIL r88 and later support
USB packages; TAK Rig vc300 introduces External Maps compatibility. The v1
manifest and raster MBTiles format is unchanged by Android MTP support.
