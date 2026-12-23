# Global Configuration

MageBox stores global settings in `~/.magebox/config.yaml`.

## Viewing Configuration

```bash
magebox config show
```

Output:
```yaml
dns_mode: dnsmasq
default_php: "8.2"
tld: test
portainer: false
elasticvue: false
auto_start: false
```

## Setting Values

```bash
magebox config set <key> <value>
```

Examples:
```bash
magebox config set dns_mode dnsmasq
magebox config set default_php 8.3
magebox config set tld local
magebox config set portainer true
magebox config set auto_start true
```

## Configuration Options

### dns_mode

DNS resolution method for `.test` domains.

| Value | Description |
|-------|-------------|
| `dnsmasq` | Use dnsmasq for wildcard `*.test` resolution (default) |
| `hosts` | Modify `/etc/hosts` for each domain (fallback) |

```bash
magebox config set dns_mode hosts
```

### default_php

Default PHP version for new projects.

```bash
magebox config set default_php 8.3
```

When you run `magebox init`, this version will be used unless specified otherwise.

### tld

Top-level domain for projects (default: `test`).

```bash
magebox config set tld local
```

::: warning
Changing TLD requires updating DNS configuration and regenerating SSL certificates. MageBox will automatically reconfigure dnsmasq when you change this setting.
:::

### portainer

Enable Portainer Docker management UI.

```bash
magebox config set portainer true
```

Access at `http://localhost:9000` after enabling.

### elasticvue

Enable [Elasticvue](https://elasticvue.com/) web UI for browsing OpenSearch/Elasticsearch data.

```bash
magebox config set elasticvue true
```

Access at `http://localhost:8090` after enabling. You can also use `magebox elasticvue enable`.

### auto_start

Automatically start global services when running project commands.

```bash
magebox config set auto_start true
```

### Default Services

The `config show` command also displays default service settings. These are configured directly in `~/.magebox/config.yaml`:

```yaml
default_services:
  mysql: "8.0"
  postgres: "18"       # optional; new Laravel projects use PostgreSQL
  redis: true          # or valkey: true
  opensearch: "2.19.4"
  rabbitmq: false
  mailpit: true
```

The default version of each database engine is also published on the engine's standard port: 3306 for MySQL (or MariaDB, when no MySQL container runs) and 5432 for PostgreSQL. See [`default_services`](/reference/config-options#default-services).

### Profiling

Profiling tool credentials can be set in `~/.magebox/config.yaml` or via environment variables:

```yaml
profiling:
  blackfire:
    server_id: "your-server-id"
    server_token: "your-server-token"
    client_id: "your-client-id"
    client_token: "your-client-token"
  tideways:
    access_token: "your-cli-token"    # for the `tideways` CLI command
    environment: "local_alice"        # environment label for the daemon
```

::: info Per-project Tideways API key
The Tideways **API key** is per Tideways project and is **not** stored in
the global config. Set it in each Magento project's `.magebox.local.yaml`:

```yaml
php_ini:
  tideways:
    api_key: "your-project-key"
```

See the [Tideways guide](/services/tideways#credential-storage) for details.
:::

Environment variables take precedence:

| Variable | Description |
|----------|-------------|
| `BLACKFIRE_SERVER_ID` | Blackfire server ID |
| `BLACKFIRE_SERVER_TOKEN` | Blackfire server token |
| `BLACKFIRE_CLIENT_ID` | Blackfire client ID |
| `BLACKFIRE_CLIENT_TOKEN` | Blackfire client token |
| `TIDEWAYS_CLI_TOKEN` | Tideways CLI access token (`tideways` command) |
| `TIDEWAYS_ENVIRONMENT` | Tideways environment label for the daemon |

See [Blackfire](/services/blackfire) and [Tideways](/services/tideways) for setup guides.

## Initializing Configuration

Create the config file with defaults:

```bash
magebox config init
```

This creates `~/.magebox/config.yaml` with default values. Will not overwrite an existing config.

## Manual Editing

You can also edit the config file directly:

```bash
nano ~/.magebox/config.yaml
```

```yaml
dns_mode: dnsmasq
default_php: "8.2"
tld: test
portainer: false
elasticvue: false
auto_start: false
default_services:
  mysql: "8.0"
  redis: true          # or valkey: true
```

## Directory Structure

Global configuration creates this structure:

```
~/.magebox/
├── config.yaml          # This file
├── certs/               # SSL certificates
├── nginx/
│   └── vhosts/          # Nginx configurations
├── php/
│   └── pools/           # PHP-FPM pool configs
├── docker/
│   ├── docker-compose.yml
│   └── .env
└── run/                 # Runtime files (sockets, PIDs)
```

## Environment Variables

Some settings can be overridden via environment variables:

| Variable | Config Key |
|----------|------------|
| `MAGEBOX_DNS_MODE` | dns_mode |
| `MAGEBOX_DEFAULT_PHP` | default_php |
| `MAGEBOX_TLD` | tld |

Example:
```bash
MAGEBOX_DEFAULT_PHP=8.4 magebox init mystore
```
