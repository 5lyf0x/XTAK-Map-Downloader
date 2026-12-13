# XTAK Offline Map Downloader

**Download, manage, expand and deploy offline maps.**

XTAK Offline Map Downloader is a standalone Windows application designed to simplify the acquisition, management and distribution of offline raster maps for use in disconnected, remote and field environments.

Developed as part of the XTAK ecosystem, the application allows users to maintain a centralized map library and distribute maps to compatible devices without repeatedly downloading the same geographic data.

![XTAK Offline Map Downloader — Map Library and regional map inventory](map-library.webp)

## Key Features

### Offline Map Acquisition

- Download raster map tiles into MBTiles databases.
- Built-in geographic boundaries covering all 50 United States, with California divided into Northern, Central and Southern regions.
- Custom geographic regions using polygons and rectangles.
- Configurable zoom ranges for each map.
- Import custom XML map source definitions, including compatible XML files from the [ATAK-Maps repository](https://github.com/joshuafuller/ATAK-Maps).
- Estimated download sizes before acquisition.
- Configurable download workers (1–128 per source; default 4).
- Persistent download queue with pause, resume and retry support.
- Selective recovery of failed map tiles.

### Map Library Management

- Interactive, map-based geographic library.
- Regional filtering and map inventory.
- Actual stored zoom ranges and tile counts.
- Individual map sizes and regional storage totals.
- Available storage and drive capacity monitoring.
- Import existing compatible MBTiles databases.
- Extend existing maps to additional zoom levels without unnecessarily downloading existing tiles.
- Merge compatible MBTiles databases while preserving existing tiles.
- Relocate the map library to another storage device with integrity verification.
- Recover access to disconnected or relocated map libraries.

### Map Distribution

Export individual maps or entire collections to:

- USB flash drives
- External hard drives and SSDs
- SD and microSD cards
- Android phones and tablets through USB/MTP
- Local and accessible filesystem folders
- ZIP archives

Exports include integrity verification, progress reporting, estimated completion times and SHA-256 checksums.

Existing verified maps at supported destinations can be skipped during subsequent exports, reducing unnecessary data transfers.

### User Interface

- Interactive geographic map library.
- Ten selectable map appearance styles.
- Light and dark interface modes.
- Live download and export progress.
- Persistent application preferences.
- Browser-based interface hosted locally on the computer.

## Compatibility

XTAK Offline Map Downloader is designed to provide a centralized offline map library for multiple mapping and situational awareness applications.

| Application | Compatibility |
|---|---|
| ATAK | Supported via compatible raster MBTiles files |
| XTAK | Supported |
| XTAK VEIL | Supported, including direct USB map access |
| TAK Rig | Supported |
| TAK Map | Supported, including direct USB map access |
| Other MBTiles-compatible applications | Format-dependent compatibility |

The application generates standard raster MBTiles databases, allowing users to download maps once and distribute them across multiple compatible platforms.

Support for additional mapping applications and export formats is planned as development continues.

ATAK compatibility refers to compatible individual raster MBTiles files; r12 does not provide a dedicated ATAK export mode. Supported raster formats include PNG, JPEG and WebP. Compatible imported databases may use XYZ or TMS tile storage schemes.

### XML Map Sources

XTAK Offline Map Downloader supports compatible MOBAC-format XML map source definitions from the [ATAK-Maps GitHub repository](https://github.com/joshuafuller/ATAK-Maps). Download individual `.xml` files and import them into the downloader to configure online imagery sources for offline acquisition. Compatibility depends on the source format, provider availability, authentication requirements and download permissions.

## Getting Started

### System Requirements

- Windows 11, 64-bit
- A modern web browser
- Sufficient storage for the selected map regions
- Internet access when downloading new map tiles

No installation, administrator privileges, Python, .NET runtime or Go development environment is required for normal use.

### Installation

1. Download the [Windows x64 ZIP package](XTAK-VEIL-Maps-Downloader-v0.1.0-r12-Windows-x64.zip) directly from this repository.
2. Extract the entire archive into a folder of your choice.
3. Run `XTAK-VEIL-Maps-Downloader.exe`.
4. The application will open its interface in your default web browser.
5. Configure your map library and import authorized map sources.

Keep the application launcher running while downloads or exports are in progress.

### Upgrading

Close the existing application using Quit, extract the new release into a separate folder and launch the updated executable using the same Windows account and profile. If you use a custom `--data` path, retain that path.

Existing map files, download queues, map sources, custom regions and application preferences are retained.

## Offline Operation

Internet connectivity is required to acquire new map tiles from online providers. Once maps have been downloaded, existing map library management, compatible map imports, merging and exports can operate without an internet connection.

The application interface is hosted locally and does not require a cloud service.

## Data Integrity

XTAK Offline Map Downloader incorporates several safeguards to protect existing map libraries and exported data:

- SQLite database integrity checks.
- SHA-256 checksum verification.
- Staged import and export operations.
- Existing tile preservation during compatible map merges.
- Destination storage capacity checks.
- Verified library relocation.
- Persistent download recovery checkpoints.
- Explicit confirmation for destructive operations.

Users should maintain backups of important map databases.

## Documentation

- [Illustrated User Guide (r11; still applicable)](USER-GUIDE-r11.pdf)
- [Map Package Format Specification](PACKAGE-FORMAT.md)
- [Detailed Application Documentation](README.txt)
- [Build Validation Report](VALIDATION.txt)

## Building from Source

The application is developed in Go with an embedded HTML, CSS and JavaScript interface.

To build the Windows x64 executable, install Go 1.23 or later and run `BUILD-WINDOWS.ps1` from the source directory in PowerShell.

The Windows build uses the system SQLite library and does not require third-party Go modules.

## Map Sources and Licensing

Users are responsible for ensuring that they have authorization to download, store and distribute imagery obtained from their selected map providers.

The application does not grant access rights to commercial map services or bypass provider restrictions.

Downloaded map data and imagery remain subject to their respective provider licenses and attribution requirements.

## r12 Worker Update

- Supports 1–128 download workers per source (default 4).
- Expands HTTP connection pooling and cancels outstanding requests when a job pauses or is cancelled.
- Retains bounded 128-tile batches, single-writer SQLite transactions, existing maps, profiles and settings.
- Provider throttling retains pause/manual-resume behavior; respect provider limits.
- [Source ZIP](XTAK-VEIL-Maps-Downloader-v0.1.0-r12-Source.zip) and [r12 notes](RELEASE-NOTES.txt).

## Development Status

**Current version:** v0.1.0-r12

XTAK Offline Map Downloader is under active development. The current build is a portable field-test candidate.

Automated regression, browser interaction, upgrade preservation and export tests are performed during development. Native Windows hardware compatibility and large-scale map operations remain subject to field validation.

---

**Part of the XTAK ecosystem.**

Designed for reliable access to geographic information when connectivity is limited or unavailable.
