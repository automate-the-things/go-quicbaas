# Device statements: the pinned documents

> **Status: REFERENCE** · Last verified: 2026-12-29
> The standards of row `device-attestation`, by number and version. A description, not a copy.

| Document | Title | Pinned at | Implemented in |
|---|---|---|---|
| DMTF DSP0274 | Security Protocol and Data Model (SPDM) Specification | 1.1.5, 1.2.4, 1.3.3 and 1.4.1, one for each version a device may speak | planned, row `device-attestation`: [docs/plans/4706.md](../plans/4706.md) |
| PCI Express Base Specification | Data Object Exchange, the mailbox SPDM travels in | 6.0, section 6.30 | planned, the same row |

DMTF publishes DSP0274 at <https://www.dmtf.org/dsp/DSP0274>. The PCI-SIG gives its specification to its members only, so there is no copy.

The format of a statement and its check are go-xkms's (row `device-evidence`). Its reference folder has the copies of the DMTF documents.
