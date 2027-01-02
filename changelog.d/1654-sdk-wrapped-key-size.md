### Fixed

- `GenerateWrappedDataKey` of the Go SDK honours `KeySize`. A size of 128, 192
  or 256 bits gives an AES data key of that size, zero leaves the choice to the
  server (256 bits), and any other size is refused as invalid input before a
  request is sent. Before, the size was dropped and the server wrapped a
  256-bit key whatever was asked for (#1654).
