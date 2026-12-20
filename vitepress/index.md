---
layout: home

hero:
  name: "MageBox"
  text: "Native Magento Development"
  tagline: Native Magento Development Environment
  image:
    src: /logo.svg
    alt: MageBox
  actions:
    - theme: brand
      text: Get Started
      link: /guide/what-is-magebox
    - theme: alt
      text: View on GitHub
      link: https://github.com/qoliber/magebox

features:
  - icon: 🚀
    title: Native PHP/Nginx
    details: PHP-FPM and Nginx run on your machine. Direct file access, maximum performance.

  - icon: 🐳
    title: Docker Services
    details: MySQL, Redis/Valkey, OpenSearch, RabbitMQ in containers. Zero conflicts.

  - icon: 🔄
    title: Multi-PHP
    details: Switch PHP versions per project. Run 8.1 and 8.4 simultaneously.

  - icon: 🔒
    title: Team Server
    details: Centralized SSH key management with Certificate Authority. ISO 27001 ready.

  - icon: 🛡️
    title: Security First
    details: MFA, audit logging, encrypted storage, time-limited SSH certificates.

  - icon: 👥
    title: Team Collaboration
    details: Project-based access control. Invite users, manage permissions.
---

## Quick Start

```bash
# Install
brew tap qoliber/magebox
brew install magebox

# First-time setup
magebox bootstrap

# Create a new project
magebox new mystore
```

## Supported Services

- **Database**: MySQL 5.7, 8.0, 8.4 / MariaDB 10.4–11.4 / PostgreSQL 15–19 (Laravel)
- **Cache**: Redis / Valkey
- **Search**: OpenSearch 2.x / Elasticsearch 7.x, 8.x
- **Queue**: RabbitMQ
- **Mail**: Mailpit
- **HTTP Cache**: Varnish

## Platform Support

- macOS (Intel & Apple Silicon)
- Linux (Ubuntu, Debian, Fedora, Arch)
- Windows WSL2
