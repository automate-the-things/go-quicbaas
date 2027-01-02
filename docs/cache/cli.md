# Cache — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> The `quicbaas cache` commands. Feature folder: `docs/cache/`.

## Scope

These commands do not reach the server's cache. `stats`, `clear`, `enable`, `disable` and `warm` build an empty cache inside the command itself, from the configuration file the command loads, and drop it on exit. So `stats` always shows empty counters, and `clear`, `enable`, `disable` and `warm` change nothing on a server.

To read, clear or resize the cache of a running server, use the REST, gRPC or MCP operations in [api.md](api.md).

`quicbaas cache config` is useful: it prints the cache settings of the loaded configuration file.

## Common flags

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--output` | string | `table` | `json`, `yaml`, `table` or `raw` (short text) |

The global `quicbaas` flags apply too. `--config` selects the configuration file and `--timeout` (default `30s`) bounds `warm`.

## `quicbaas cache config [entity-type]`

Prints the global cache settings and the entity settings, or those of one entity type. It takes no flags of its own.

```bash
quicbaas cache config --config quicbaas.yaml
quicbaas cache config user --output json
```

## `quicbaas cache stats [entity-type]`

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--details` | bool | `false` | Sets `show_details` in the JSON and YAML output |

```bash
quicbaas cache stats
```

## `quicbaas cache clear [entity-type]`

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--yes`, `-y` | bool | `false` | Do not ask for confirmation |

Without `--yes` the command asks first, and any answer but `y` or `yes` prints `Cache clear cancelled`. An entity type is refused with `caching is not enabled for entity type` when its own entry has `enabled: false` or `cache.enabled` is `false`. An entity type with no entry is accepted.

## `quicbaas cache enable <entity-type>` and `quicbaas cache disable <entity-type>`

Each takes exactly one entity type and no flags of its own. The setting is not saved. An entity already in the requested state is reported as a success. To change the settings that `config` prints, edit `cache.entities` in the configuration file.

## `quicbaas cache warm`

Reads keys by prefix from the server into the command's own cache, and reports how many it read.

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--prefix` | string, repeatable | none, required | Key prefix to read |
| `--rate` | int | `0` | Keys per second; 0 is no limit |
| `--max-keys` | int | `0` | Most keys to read; 0 is no limit |
| `--batch-size` | int | `100` | Keys read between two waits when `--rate` is set |

```bash
quicbaas cache warm --prefix "user:" --max-keys 1000
```

The command needs a `max_size` above 0 and a `default_ttl` that is not negative in the configuration. When a read fails or the timeout passes, it prints the state `failed` and still exits with status 0.

Without a prefix the command fails with `no prefixes specified; use --prefix flag to specify key prefixes to warm`.
