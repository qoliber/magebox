# WordPress Support

MageBox runs WordPress sites with the same native PHP-FPM, nginx, SSL and Docker services it uses for Magento. WordPress projects get their own nginx vhost and are served from the project directory itself, where a classic WordPress installation keeps `index.php`.

## Quick Start

### 1. Initialize the project

```bash
cd /path/to/your/wordpress-site
mbox init --type wordpress
```

This creates a `.magebox.yaml` with `type: wordpress`:

```yaml
name: myblog
type: wordpress
domains:
  - host: myblog.test
php: "8.3"
services:
  mysql: "8.4"
  valkey: true
  mailpit: true
```

The services come from your global defaults. OpenSearch and RabbitMQ are left out, because WordPress does not use them without a plugin. Add them by hand if you need them.

### 2. Point WordPress at the MageBox database

`mbox start` creates a database named after the project, with hyphens replaced by underscores. Set it in `wp-config.php`:

```php
define( 'DB_NAME', 'myblog' );
define( 'DB_USER', 'root' );
define( 'DB_PASSWORD', 'magebox' );
define( 'DB_HOST', '127.0.0.1:33084' );
```

In a Bedrock project, set the same values as `DB_NAME`, `DB_USER`, `DB_PASSWORD` and `DB_HOST` in `.env`.

The port depends on the database version: MySQL 8.0 is `33080`, MySQL 8.4 is `33084`. See [Service Ports](/reference/ports) for the full list, or run `mbox config --json` to read the exact host and port for this project.

### 3. Start the project

```bash
mbox start
```

The site is available at `https://myblog.test`. When you install WordPress, or import a database from another environment, set its site address to that URL:

```bash
wp option update home 'https://myblog.test'
wp option update siteurl 'https://myblog.test'
```

## Document Root

When a domain sets no `root`, MageBox picks one:

1. If `wp-load.php` is in the project directory (a classic installation), the project directory itself is the document root.
2. Otherwise the first of `pub`, `public`, `web`, `htdocs` and `httpdocs` that exists. This finds `web/` in a [Bedrock](https://roots.io/bedrock/) project.
3. Otherwise the project directory.

Set `root` to use another directory:

```yaml
domains:
  - host: myblog.test
    root: wordpress
```

Hidden files such as `.magebox.yaml`, `.env` and `.git` are never served, even when the document root is the project directory.

## The WordPress Vhost

Compared with the Laravel vhost, the WordPress vhost:

| Feature | Behaviour |
|---------|-----------|
| Pretty permalinks | Requests for missing files go to `index.php` |
| `robots.txt` | Served by WordPress when the file does not exist |
| Uploads | Up to 64 MB per request, matching the PHP-FPM limits |
| PHP in uploads | `wp-content/uploads` and Bedrock's `app/uploads` never run PHP |

Add your own rules in `.magebox/nginx/*.conf`, for example the rewrites a subdirectory multisite needs:

```nginx
# .magebox/nginx/multisite.conf
if (!-e $request_filename) {
    rewrite /wp-admin$ $scheme://$host$uri/ permanent;
    rewrite ^(/[^/]+)?(/wp-.*) $2 last;
    rewrite ^(/[^/]+)?(/.*\.php) $2 last;
}
```

## Mail

With `mailpit: true`, PHP's `mail()` is routed to Mailpit, so emails sent by WordPress and its plugins show up at `http://localhost:8025` without an SMTP plugin.

## Object Cache

Redis or Valkey listens on `127.0.0.1:6379`. A Redis object cache plugin connects to it with its default settings.

## Limitations

- `mbox expose` does not rewrite WordPress URLs. WordPress redirects every request to the address stored in `wp_options`, so a tunnel URL redirects back to your `.test` domain.
- The WordPress vhost does not route through Varnish.
- `mbox new` creates Magento and MageOS projects only. Install WordPress with WP-CLI or Composer, then run `mbox init --type wordpress`.
