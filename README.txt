XTAK OFFLINE MAP DOWNLOADER — v0.1.0-r12

R12: DOWNLOAD WORKER CAPACITY
Map Sources > Workers accepts 1–128 workers per source (default 4, unchanged).
Existing source settings are preserved. Changes apply on the next job start
or resume, not mid-batch. HTTP idle connections support the larger pool;
SQLite writes remain single-writer, bounded 128-tile transactions. Access
and throttling errors pause the source and cancel outstanding requests.
Respect provider limits and Retry-After; resume manually at a lower worker
count if required. Narrow rows and cached tiles may use fewer workers.
USER-GUIDE-r11.pdf is the unchanged prior illustrated guide; this README
documents the r12 worker update.

R11: HEADER, LIBRARY ACTIONS AND CAPACITY
The header logo is removed. Extend Zoom replaces Extend Map. Inventory action
buttons are right aligned; region dropdown and selection buttons share one
height and no visible filter label. Library disk free/capacity reports only
the configured library volume. It refreshes at startup, every five minutes,
when Map Library opens (resetting the timer), and after relocation/relink or
connection status changes. Map sizes and download progress still refresh
frequently. If the library identity or volume is unavailable, the indicator
reports Drive unavailable. Export and migration preflights still independently
check destination capacity as required.

R9: PERFORMANCE AND ACTUAL LIBRARY METADATA
The import preview compares indexed tile coordinates before staging. If all
incoming coordinates already exist, confirm No Changes. The operation
rechecks the coordinates and returns without a full checksum, staging copy,
database mutation or profile update. This is a coverage comparison, not
proof of identical imagery or full integrity. Any merge that adds tiles
still performs r8's full verification and staged publication. Unindexed
maps fall back to the verified path. Cancel Comparison cancels between SQL
statements/batches; a running SQLite statement can delay cancellation.

The Map Library shows actual database zoom extrema and tile counts separately
from the requested download range. A background read-only display cache
refreshes idle maps; these observations never authorize a checksum shortcut.
New exports hash source bytes during streaming and read back each destination.
Matching USB/local/MTP exports are skipped only after hashing the current
source and reading back the actual destination; manifests alone are not trusted.
Windows read-only sharing denies writes/deletion while source guards are held.
ZIP exports still create and verify a new complete archive. Space preflight
remains conservative for exports, even when maps may later be skipped.
Transfers use a bounded 1 MiB buffer; MTP respects the device's optimal chunks.
Persistent checksum caching, same-volume rename relocation and migration hash
shortcuts are deferred; existing verified migration/recovery remain intact.
Close other map-writing applications. Native Windows and physical Android/USB
performance and sharing behavior require field tests.

R8: IMPORT CONFLICT AND MERGE
Use Map Library > Import existing MBTiles. Enter the absolute USB file path,
region, matching map name and actual incoming XYZ/TMS storage scheme. The
inspection dialog shows existing and incoming zoom ranges, sizes and tile
counts. Choose Merge Missing Tiles and explicitly confirm imagery and row
orientation. Existing coordinate bytes win, incoming coordinates translate to
the destination storage orientation. No provider download is performed.
The original USB file is read-only. The working copy is staged on the library
drive and published only after verification. Existing ID/path/source retained.
The requested zoom range is preserved separately from actual stored zooms.
Merged coverage is marked Incomplete until explicitly accepted as partial or
verified by an authorized download; enable Include incomplete maps to export
immediately. No map package format change. Use exFAT or NTFS for large files.
Replace is destructive and requires separate confirmation, matching raster
format and storage orientation. Separate import asks for a unique name and
leaves source unassociated. Registration of an untracked file does not modify
its bytes. Cancel before publication; some integrity checks are not interruptible.
If publication recovery is required, reconnect the original library and restart
r9. Interrupted pre-publication staging folders (.r8-import-*) may remain;
inspect them before deleting, with downloader closed. Do not remove the
profile's map-import.json journal until recovery has completed.
The r8 UI accepts ordinary flat 256-pixel raster MBTiles (PNG/JPEG/WebP);
normalized, unsupported layouts and ambiguous metadata are rejected rather
than rewritten. Explicit confirmation is required for source identity, which
cannot be proven from names or image samples. Free-space estimates are
conservative; actual space needs depend on indexes and SQLite working files.
Native Windows and large-file hardware field tests are still required.

=====================================
Windows 11 x64 portable release candidate

UPGRADING FROM R1 THROUGH R10
Use Quit in your existing version and close its launcher before starting r12. Extract r12 into a
fresh application folder and run the new EXE under the same Windows account.
The existing %APPDATA%\XTAK\VEIL Maps Downloader profile and library path are
unchanged. No import, migration, or re-download is required. Do not delete
that profile or your map library. The existing queue, source authorizations,
custom regions, map IDs, files and download checkpoints are retained. If you
used --data before, use the same --data path with r12.

R7 MOVE MAP LIBRARY
Open Settings. Select a destination drive, use Browse / Create Folder, or
enter an existing absolute empty folder path. Check destination, review the
estimated free-space requirement and any unregistered MBTiles warning, select
Keep original files as a backup if desired, and click Move Map Library.
For the first real Windows migration, enable the backup option. The launcher
and both storage devices must remain connected. Close any other applications
or profiles using these MBTiles files. Never manually move files while the
application is running.

The worker pauses active downloads, waits for closed SQLite connections,
rechecks the source and destination, copies only registered files using their
relative paths, flushes each destination file, verifies SHA-256 and SQLite
quick_check, and commits the new library path and map paths together. The
originals are only removed after profile commit and an additional hash and
integrity check; backup mode leaves them in place. The destination must be an
empty directory: no overwrites or merges. Unregistered files remain where
they are; empty old folder structures and identity markers may remain. The
copy/verify ETA excludes final integrity checks and cleanup. Cancel is
cooperative and stops being available once final commit begins. A blocking
SQLite or OS I/O call may delay cancellation. On failure before commit, the
original is authoritative. A journal in the profile records interrupted
moves; on restart the committed state is authoritative and leftover files
are retained for inspection. If retrying, select a new empty directory or
inspect and safely clear the incomplete destination yourself. Never delete
an original library based on the presence of copied files alone.

The app introduces a small .xtak-library-id file in the working library and
a library-id file in the profile; a successful move records a fresh identity
in state.json. Keep these intact. Missing or mismatched library roots block
map operations instead of silently creating replacements. Reconnect and use
Retry connection; if the drive letter changed, choose Locate library and
select the matching root, then explicitly confirm Relink original library.
Old backups have a different identity and cannot be relinked as the current
library. Legacy profiles with missing databases may require reconnecting and
locating the complete original library to establish identity. Relinking is
manual, not automatic drive-letter reassignment. Native USB removal, Windows
filesystem and large-file behavior require physical field testing. NTFS is
recommended for the Windows working library. Android MTP remains export-only.

R6 EXTEND IMPORTED MBTILES
In Map Library, choose Extend Zoom on the imported map. Select the matching,
authorized download source, requested zoom range, and whether to refresh.
Confirm that the provider matches the imagery and the original stored XYZ/TMS
row orientation. By default only absent tiles within the selected coverage
are fetched. Existing maps, IDs, paths, stored row schemes, tile contents,
and export IDs remain unchanged. New imports can optionally select a source.
The Regions queue also offers a confirmation for a matching imported name;
once associated, subsequent downloads use the existing imported database.

The extension checks SQLite integrity, flat writable raster tables, unique
coordinate storage, valid coordinates, metadata and sample tile format and
256-pixel dimensions (up to three samples per zoom). It does not infer the
original orientation or visually compare imagery to a provider. Confirm the
source and row scheme yourself. If incompatible, the map remains usable
for offline viewing; do not delete or rename it to bypass the checks.
Normalized/view-based MBTiles and other unsupported layouts cannot be extended.
Large databases may take time to preflight and recheck at download start.
The first extension or provider reassociation discards imported downloader
checkpoint and failure bookkeeping, not existing tiles. A new queue range
scans that range, while a paused same-run extension resumes its checkpoints.
Stored tile counts and min/max zoom metadata are recomputed; the download
queue displays the requested range rather than every zoom stored in the file.
Existing bounds are retained/expanded. Keep a backup before extending an
important map, and close any other application writing the MBTiles database.
Re-export updated maps normally; package format v1 is unchanged.

R5 ANDROID USB EXPORT (WINDOWS PORTABLE DEVICES / MTP)
Connect the phone or tablet with a data-capable USB cable, unlock it, and
choose File transfer / Android Auto (MTP) in the USB notification. In Map
Library, select the desired maps, then select Android phone / tablet (USB)
in Export type. Refresh devices if necessary; select the correct device.
Use Select device folder to browse the exposed internal shared storage or
SD card. Create Folder makes a new folder at the current level and opens it.
Repeat to create nested folders. Select this folder remembers the destination
per device. Confirm replacement and select Verify and export.

Direct export adds XTAK-VEIL-MAPS beneath the chosen folder, unless the chosen
folder is already that package root. The existing USB / SD / local folder and
ZIP64 options are retained. Their folder browser also supports Create Folder.
On TAK Rig vc300 or newer, choose Basemap > External Maps and select the exported
location. No format change, ADB, USB debugging or Android companion app required.

Android exports use the native Windows WPD COM API. Selected files and metadata
are streamed to uniquely named temporary objects, read back and SHA-256 checked
before publishing. Device-reported capacity and maximum object size are checked
when available; unknown capacity is shown as unavailable. A verified temporary
rename is required before replacing prior files. Existing destination files
are renamed to backups before new files are promoted. Unrelated manifest maps
remain. Cancel is cooperative before final publication. Once finalizing, do not
unplug the cable; MTP is not transactional. A disconnection, failed device rename
or process termination can leave temporary objects or backups. If a backup
remains, the next export refuses to replace that package until it is inspected.
Restore any affected original file from its named backup or use a separate
folder and re-export from the unchanged Windows library. Do not delete old
backups until the published package has been verified. Do not use the package
on the Android device during an update. Locked devices, charging-only mode,
protected directories, driver limitations and devices without writable MTP
storage can prevent access. Physical Android, Windows WPD and >4 GiB MTP
transfers have not been tested in this build environment. The user field-tested
r5 Android tablet export and TAK Rig rendering successfully; r6 preserves
the same export implementation and requires native field testing.

R4 UNRESOLVED TILE MANAGEMENT
In Downloads, select View failed tiles. The dialog displays XYZ coordinates,
the stored last failure reason, and counts/timestamps of committed unsuccessful
requests recorded from r4 onward. Earlier attempts and timestamps are unknown.
Use the page controls, Show on map for a local geographic footprint, Copy
failure details for the displayed page, and Retry selected for selected rows.
Accept partial retains the unresolved records and explicitly acknowledges gaps;
exports are still marked partial, and later retries remain available. Existing
r3 failure rows are read without a migration. The first subsequent download
adds an optional history table in the existing MBTiles. Unresolved history
is retained until the tile is recovered. Limits and provider access policies
are unchanged. Do not enable Refresh existing tiles to recover a few failures.

R3 STORAGE REPORTING
Map Library shows actual MBTiles file lengths, per-region and total registered
map sizes (including SQLite WAL/SHM/journal lengths if present), disk capacity
and available space. Downloads show live file sizes, refreshed every two
seconds in Downloads/Map Library. These are logical file lengths, not physical
allocated blocks or a recursive directory scan. Missing files are identified.
Selection size reflects the MBTiles files to be exported. The destination
preview and backend preflight require room for the full selected data plus
estimated manifest/archive/filesystem overhead (not a guaranteed exact
allocation calculation). No credit for existing published files is applied
because they remain until staging succeeds. Space is checked again after
source verification. No profile migration or package format changes.

R2 EXPORT IMPROVEMENTS (RETAINED)
Both export types display byte-based preparation, copy and verification
progress, current map, elapsed time and estimated remaining time during copy
and verification. Copy/verify rate is a combined processing rate, not a pure
USB write speed. Progress stays below 100% until publication succeeds. The
terminal message stays visible until dismissed or another export starts
(in the running session). Cancel is supported until finalization; SQLite
integrity checking or blocking disk I/O may delay cancellation. USB exports
stage every selected file before replacing any published map, requiring
enough free space for the total selected files. Do not disconnect the drive
during finalization; a physical I/O failure during finalization can leave
a partially published package. The Windows library remains unchanged; retry
export to repair the package. ZIP verification checks archive CRC and map
SHA-256. USB export reports safe to eject only after successful publication;
always use Windows eject.


QUICK START
1. Extract the entire distribution ZIP into a local folder.
2. Run XTAK-VEIL-Maps-Downloader.exe. No installer, administrator access,
   Python, .NET or Go installation is required for normal use.
3. The launcher opens your default browser to an authenticated loopback-only
   interface. If the browser does not open, copy the complete URL (including
   the fragment after #) displayed in the launcher window. Do not share it.
4. Keep the launcher window open during downloads and exports. Use Quit to exit.
5. In Settings, use Move Map Library to choose or relocate the local library.
   Defaults: %USERPROFILE%\XTAK VEIL Maps; profile and saved queue:
   %APPDATA%\XTAK\VEIL Maps Downloader (Go's Windows UserConfigDir).
6. In Map Sources, import one or several VEIL/ATAK/MOBAC customMapSource XML
   files, or an XML folder. Select each source, confirm you have permission
   for the intended download and redistribution, and Save source. Two original
   USGS example definitions are included. They are not authorized by default.
   Google/Esri or other commercial source definitions are not pre-enabled.
7. In Regions, select one or more of the 52 regions (all 50 states; California
   split into Northern, Central and Southern). You can draw or enter your own
   geographic polygon/rectangle. Select map types and independent zoom ranges.
   Estimate size before queuing. The coverage preview is a local boundary map,
   not a live satellite/street basemap.
8. In Downloads, monitor, pause, resume and retry jobs. Queue state and tile
   checkpoints persist across restarts. Normal mode skips already stored tiles;
   Refresh mode requests existing tiles again. Each job has configurable source
   workers (1–128); one map job runs at a time.
9. In Map Library, select completed maps and choose ZIP export or direct folder/
   USB export. For a ZIP, enter the full output filename, such as
   D:\VEIL-Maps.zip. For direct USB, select/enter the drive root, such as E:\.
   Confirm same-name replacement when necessary; verify export status before
   disconnecting the drive. Prefer exFAT/NTFS for large files. Never unplug the
   drive during an export. Direct USB mode is also usable with a local folder.
10. For current VEIL versions, individual raster MBTiles files can be imported
    using the existing node-local offline-map importer. Automatic USB discovery
    and direct-from-USB tile serving are supported by VEIL r88 and newer
    compatible releases.

FORMAT
XTAK-VEIL-MAPS/
  manifest.json
  SHA256SUMS
  Southern California/
    manifest.json
    <map source name>.mbtiles
  Central California/
    ...
Each map is a standard raster MBTiles SQLite database, with TMS tile rows for
newly downloaded maps. Imported MBTiles can specify TMS or XYZ. Provider
attribution and actual zoom range are recorded. Exported map manifests do not
contain source URLs/API tokens. Package manifest schema v1 is defined in
PACKAGE-FORMAT.md. ZIPs are verified after writing; Go's ZIP writer supports
ZIP64 automatically when necessary. Partial maps are excluded unless explicitly
selected for partial export. Existing unrelated region/map records are preserved
on folder export when the existing package manifest is valid.

TECHNICAL AND TEST LIMITS
- Windows 11 x64 target; executable cross-compiled on Linux. Native Windows
  launch, winsqlite3.dll runtime calls, drive detection and browser rendering
  still require real Windows field testing. It is unsigned; Windows may display
  a reputation warning. Do not bypass security warnings on untrusted files.
- Architecture adjustment: portable Go executable with embedded HTML/CSS/JS
  served on authenticated 127.0.0.1, instead of the previously proposed WPF UI.
  Windows system SQLite (winsqlite3.dll) and an installed browser are used.
- Raster 256px PNG, JPEG and WebP. No vector, WMS/WMTS capabilities discovery,
  provider-specific token refresh, or automatic license grants. Provider
  availability, declared zoom bounds and quotas remain applicable. No low
  arbitrary zoom cutoff: the shared VEIL exact world-pixel precision boundary
  is Z44; actual provider zoom ranges are enforced. Large requests can take a
  very long time; estimates above Z13 are geometric approximations. Size
  estimates are tile payload only and exclude database and archive overhead.
- Browser test in the build environment was blocked by its administrator's
  navigation policy. No actual live commercial or USGS tile service was used. R3 has JavaScript
  renderer harness tests but no real Windows browser validation.
- Actual USB hardware, >4 GB ZIP64/MBTiles, and multi-day download workloads
  have not been field tested. Direct folder/ZIP export passed synthetic tests.
- No VEIL node changes are included in this package.

BUILD FROM SOURCE
Install Go 1.23 or newer, then run BUILD-WINDOWS.ps1 in the source directory.
Windows build uses no third-party Go modules; CGO is disabled. Linux test build
uses system SQLite and its headers (CGO enabled). See VALIDATION.txt.

r10 MAP LIBRARY
The Map Library now opens as a map-first workspace with a live inventory table.
Hover highlights a preset; clicking selects one region and clicking it again
clears the filter. Select shown and Select completed operate on the visible
inventory; selections outside a newly selected region are cleared. The region
filter also lists custom regions (custom polygons are not drawn on the preset
map). All 52 built-in presets have offline outlines; Alaska and Hawaii are
insets. Region shading is registered inventory, not verified tile coverage.
Settings > Map Appearance offers all ten approved styles, with Midnight Blue
as the default. A style change is persisted immediately; Restore Default
resets only the style. Completed and accepted-partial jobs are hidden on the
Downloads page, but remain in the profile and Map Library. Extend, retry and
delete remain available through the library (delete removes the map file).
The executable filename, existing AppData profile path, map package v1 and
all export destinations are unchanged. For other MBTiles-capable apps such as
ATAK, use an individual exported standard TMS raster MBTiles file; actual
ATAK version compatibility has not been field-tested. No separate ATAK export
mode or automatic XYZ-to-TMS conversion is included.
