# Service Ports

Reference for all service ports used by MageBox.

## Port Overview

| Service | Port | Protocol | Purpose |
|---------|------|----------|---------|
| Nginx HTTP | 80 | HTTP | Web server |
| Nginx HTTPS | 443 | HTTPS | Web server (SSL) |
| MySQL 5.7 | 33057 | TCP | Database |
| MySQL 8.0 | 33080 | TCP | Database |
| MySQL 8.4 | 33084 | TCP | Database |
| MariaDB 10.4 | 33104 | TCP | Database |
| MariaDB 10.6 | 33106 | TCP | Database |
| MariaDB 11.4 | 33114 | TCP | Database |
| PostgreSQL 15–19 | 54315–54319 | TCP | Database (Laravel) |
| Default MySQL/MariaDB | 3306 | TCP | Database, also on its version port |
| Default PostgreSQL | 5432 | TCP | Database, also on its version port |
| Redis/Valkey | 6379 | TCP | Cache/Sessions |
| OpenSearch | 9200 | HTTP | Search |
| Elasticsearch | 9500 | HTTP | Search |
| RabbitMQ AMQP | 5672 | AMQP | Message queue |
| RabbitMQ Management | 15672 | HTTP | Management UI |
| Mailpit SMTP | 1025 | SMTP | Email capture |
| Mailpit Web | 8025 | HTTP | Email UI |
| Varnish | 6081 | HTTP | Cache |
| Portainer | 9000 | HTTP | Docker UI |
| Elasticvue | 8090 | HTTP | Search UI |

### Only Reachable From This Machine

Docker services are published on `127.0.0.1`, so other devices on your network cannot connect to them. They use well-known passwords or none at all, and Docker bypasses the firewall on Linux.

To reach a service from another machine, for example when MageBox runs in a VM, use an SSH tunnel:

```bash
# MySQL 8.0 on the MageBox machine, available on local port 33080
ssh -L 33080:127.0.0.1:33080 user@magebox-machine
```

Containers in the `magebox` Docker network reach the services by container name, such as `magebox-mysql-8.0:3306`. On Linux, containers outside that network can no longer use `host.docker.internal` with these ports; connect them to the `magebox` network instead.

Containers created by an older MageBox version keep their old port binding until `magebox start` in a project that uses them, or `magebox global start`, recreates them. The data is kept.

## Database Ports

### Port Naming Convention

Each database engine and version has its own port, computed from the version:

- **MySQL and MariaDB:** 33000 + major × 10 + minor
- **PostgreSQL:** 54300 + major

| Version | Calculation | Port |
|---------|-------------|------|
| MySQL 5.7 | 33000 + 57 | 33057 |
| MySQL 8.0 | 33000 + 80 | 33080 |
| MySQL 8.4 | 33000 + 84 | 33084 |
| MariaDB 10.4 | 33000 + 104 | 33104 |
| MariaDB 10.6 | 33000 + 106 | 33106 |
| MariaDB 10.11 | 33000 + 111 | 33111 |
| MariaDB 11.4 | 33000 + 114 | 33114 |
| PostgreSQL 17 | 54300 + 17 | 54317 |
| PostgreSQL 18 | 54300 + 18 | 54318 |

A version not in this table, such as MariaDB 11.8 (33118), gets its port from the same formula.

The version set in `default_services` is also published on the engine's standard port: 3306 for MySQL, or for MariaDB when no MySQL container runs, and 5432 for PostgreSQL.

### Why Different Ports?

Using unique ports per version allows:
- Running multiple database versions simultaneously
- Different projects with different MySQL, MariaDB or PostgreSQL versions
- No port conflicts

### Connection Strings

```bash
# MySQL 5.7
mysql -h 127.0.0.1 -P 33057 -u root -pmagebox

# MySQL 8.0
mysql -h 127.0.0.1 -P 33080 -u root -pmagebox

# MySQL 8.4
mysql -h 127.0.0.1 -P 33084 -u root -pmagebox

# MariaDB 10.4
mysql -h 127.0.0.1 -P 33104 -u root -pmagebox

# MariaDB 10.6
mysql -h 127.0.0.1 -P 33106 -u root -pmagebox

# MariaDB 11.4
mysql -h 127.0.0.1 -P 33114 -u root -pmagebox

# PostgreSQL 18
PGPASSWORD=magebox psql -h 127.0.0.1 -p 54318 -U root
```

## Web Server Ports

### Nginx

| Port | Protocol | Usage |
|------|----------|-------|
| 80 | HTTP | Redirects to HTTPS |
| 443 | HTTPS | Primary access |

### Varnish

| Port | Protocol | Usage |
|------|----------|-------|
| 6081 | HTTP | Cache layer |

Access your site:
- **Direct**: https://mystore.test (port 443)
- **Via Varnish**: http://mystore.test:6081

## Cache & Search Ports

### Redis / Valkey

| Port | Protocol |
|------|----------|
| 6379 | TCP |

```bash
redis-cli -h 127.0.0.1 -p 6379
```

### OpenSearch

All projects share a single OpenSearch container on the fixed port **9200**,
regardless of the version configured.

```bash
curl http://127.0.0.1:9200
```

### Elasticsearch

All projects share a single Elasticsearch container on the fixed port **9500**.
It differs from OpenSearch's port so both engines can run at the same time.

```bash
curl http://127.0.0.1:9500
```

### One Shared Search Container

MageBox runs at most one OpenSearch and one Elasticsearch container for the whole
machine — not one per project or per version. When projects request different
versions, the version from your global config wins (`magebox config`), otherwise the
highest requested version is used. The container is provisioned with the largest
`memory` any project requests.

This keeps the search port stable and predictable, and avoids spinning up a separate
search container for every project.

## Message Queue Ports

### RabbitMQ

| Port | Protocol | Purpose |
|------|----------|---------|
| 5672 | AMQP | Message queue |
| 15672 | HTTP | Management UI |

Access Management UI: http://localhost:15672

## Email Ports

### Mailpit

| Port | Protocol | Purpose |
|------|----------|---------|
| 1025 | SMTP | Email capture |
| 8025 | HTTP | Web interface |

Access Web UI: http://localhost:8025

## Magento Configuration

### Database (app/etc/env.php)

```php
'db' => [
    'connection' => [
        'default' => [
            'host' => '127.0.0.1',
            'port' => '33080',  // Adjust for your MySQL version
            'dbname' => 'mystore',
            'username' => 'root',
            'password' => 'magebox'
        ]
    ]
]
```

### Redis / Valkey

```php
'session' => [
    'save' => 'redis',
    'redis' => [
        'host' => '127.0.0.1',
        'port' => '6379',
        'database' => '0'
    ]
],
'cache' => [
    'frontend' => [
        'default' => [
            'backend' => 'Magento\\Framework\\Cache\\Backend\\Redis',
            'backend_options' => [
                'server' => '127.0.0.1',
                'port' => '6379',
                'database' => '1'
            ]
        ]
    ]
]
```

### OpenSearch

```php
'system' => [
    'default' => [
        'catalog' => [
            'search' => [
                'engine' => 'opensearch',
                'opensearch_server_hostname' => '127.0.0.1',
                'opensearch_server_port' => '9200'
            ]
        ]
    ]
]
```

### RabbitMQ

```php
'queue' => [
    'amqp' => [
        'host' => '127.0.0.1',
        'port' => '5672',
        'user' => 'guest',
        'password' => 'guest'
    ]
]
```

### Email (Mailpit)

```php
'system' => [
    'default' => [
        'smtp' => [
            'host' => '127.0.0.1',
            'port' => '1025'
        ]
    ]
]
```

## Checking Port Usage

### List Used Ports

```bash
# All MageBox-related ports
netstat -tlnp | grep -E "33(057|080|084|104|106|114)|6379|9200|9500|5672|15672|1025|8025|6081"

# Or with lsof
lsof -i -P -n | grep LISTEN | grep -E "33|6379|9200|9500|5672|15672|1025|8025|6081"
```

### Check Specific Port

```bash
# Check if port 33080 is in use
lsof -i :33080
```

## Port Conflicts

### Common Conflicts

| Port | Possible Conflict |
|------|-------------------|
| 80/443 | Apache, other web servers |
| 3306 | Local MySQL installation |
| 6379 | Local Redis/Valkey installation |
| 9200 | Local Elasticsearch |

### Resolution

1. Stop conflicting services:

```bash
# Stop local MySQL
sudo systemctl stop mysql

# Stop local Apache
sudo systemctl stop apache2
```

2. MageBox uses version-specific ports for databases to avoid conflicts between projects. Search engines instead use a single shared container per engine on a fixed port (OpenSearch 9200, Elasticsearch 9500).

## Docker Port Mapping

Services bind to localhost only:

```
127.0.0.1:33080 → container:3306  (MySQL 8.0)
127.0.0.1:6379  → container:6379  (Redis)
127.0.0.1:9200  → container:9200  (OpenSearch, shared)
127.0.0.1:9500  → container:9200  (Elasticsearch, shared)
```

This means services are only accessible from your machine, not from the network.
