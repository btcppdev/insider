terraform {
  required_version = ">= 1.6.0"

  required_providers {
    digitalocean = {
      source  = "registry.terraform.io/digitalocean/digitalocean"
      version = "= 2.100.0"
    }
  }
}

provider "digitalocean" {}

variable "region" {
  description = "DigitalOcean region for the Droplet and database volume."
  type        = string
  default     = "nyc3"
}

variable "droplet_size" {
  description = "DigitalOcean Droplet slug."
  type        = string
  default     = "s-2vcpu-4gb"
}

variable "ssh_public_key_path" {
  description = "Path to the SSH public key to register when existing_ssh_key_fingerprint is empty."
  type        = string
  default     = "~/.ssh/id_ed25519.pub"
}

variable "existing_ssh_key_fingerprint" {
  description = "Fingerprint of an SSH key already registered in DigitalOcean; leave empty to register ssh_public_key_path."
  type        = string
  default     = ""
}

variable "ssh_source_addresses" {
  description = "CIDRs allowed to SSH to the beta host. Restrict these after bootstrap."
  type        = list(string)
  default     = ["0.0.0.0/0", "::/0"]
}

variable "data_volume_size_gib" {
  description = "Size of the persistent PostgreSQL volume in GiB."
  type        = number
  default     = 25
}

variable "domain" {
  description = "Existing DigitalOcean-managed DNS domain."
  type        = string
  default     = "btcpp.dev"
}

variable "subdomain" {
  description = "DNS label for the Insider beta."
  type        = string
  default     = "beta"
}

data "digitalocean_ssh_keys" "account" {}

locals {
  local_ssh_key_parts = regexall("[^[:space:]]+", trimspace(file(pathexpand(var.ssh_public_key_path))))
  matching_ssh_keys = [
    for key in data.digitalocean_ssh_keys.account.ssh_keys : key
    if length(regexall("[^[:space:]]+", trimspace(key.public_key))) >= 2 &&
    regexall("[^[:space:]]+", trimspace(key.public_key))[0] == local.local_ssh_key_parts[0] &&
    regexall("[^[:space:]]+", trimspace(key.public_key))[1] == local.local_ssh_key_parts[1]
  ]
}

resource "digitalocean_ssh_key" "deploy" {
  count      = var.existing_ssh_key_fingerprint == "" && length(local.matching_ssh_keys) == 0 ? 1 : 0
  name       = "btcpp-insider-beta-deploy"
  public_key = file(pathexpand(var.ssh_public_key_path))
}

locals {
  deploy_ssh_key = var.existing_ssh_key_fingerprint != "" ? var.existing_ssh_key_fingerprint : (
    try(local.matching_ssh_keys[0].fingerprint, digitalocean_ssh_key.deploy[0].fingerprint)
  )
}

resource "digitalocean_droplet" "insider_beta" {
  name       = "btcpp-insider-beta"
  region     = var.region
  size       = var.droplet_size
  image      = "ubuntu-24-04-x64"
  ssh_keys   = [local.deploy_ssh_key]
  monitoring = true
  ipv6       = true
  user_data  = file("${path.module}/cloud-init.yaml")

  lifecycle {
    prevent_destroy = true
    ignore_changes  = [user_data, image]

    precondition {
      condition     = var.existing_ssh_key_fingerprint != "" || length(local.matching_ssh_keys) <= 1
      error_message = "ssh_public_key_path matched more than one registered DigitalOcean SSH key; set existing_ssh_key_fingerprint explicitly."
    }
  }
}

resource "digitalocean_volume" "insider_beta_data" {
  region                  = var.region
  name                    = "btcpp-insider-beta-data"
  size                    = var.data_volume_size_gib
  initial_filesystem_type = "ext4"
  description             = "Persistent PostgreSQL data for the Bitcoin++ Insider beta"

  lifecycle {
    prevent_destroy = true
  }
}

resource "digitalocean_volume_attachment" "insider_beta_data" {
  droplet_id = digitalocean_droplet.insider_beta.id
  volume_id  = digitalocean_volume.insider_beta_data.id
}

resource "digitalocean_firewall" "insider_beta" {
  name        = "btcpp-insider-beta"
  droplet_ids = [digitalocean_droplet.insider_beta.id]

  inbound_rule {
    protocol         = "tcp"
    port_range       = "22"
    source_addresses = var.ssh_source_addresses
  }

  inbound_rule {
    protocol         = "tcp"
    port_range       = "80"
    source_addresses = ["0.0.0.0/0", "::/0"]
  }

  inbound_rule {
    protocol         = "tcp"
    port_range       = "443"
    source_addresses = ["0.0.0.0/0", "::/0"]
  }

  outbound_rule {
    protocol              = "tcp"
    port_range            = "1-65535"
    destination_addresses = ["0.0.0.0/0", "::/0"]
  }

  outbound_rule {
    protocol              = "udp"
    port_range            = "1-65535"
    destination_addresses = ["0.0.0.0/0", "::/0"]
  }

  outbound_rule {
    protocol              = "icmp"
    destination_addresses = ["0.0.0.0/0", "::/0"]
  }
}

resource "digitalocean_record" "insider_beta" {
  domain = var.domain
  type   = "A"
  name   = var.subdomain
  value  = digitalocean_droplet.insider_beta.ipv4_address
  ttl    = 300
}

output "ipv4" {
  value = digitalocean_droplet.insider_beta.ipv4_address
}

output "hostname" {
  value = "${var.subdomain}.${var.domain}"
}

output "data_volume_id" {
  value = digitalocean_volume.insider_beta_data.id
}

variable "media_bucket_name" {
  description = "Dedicated Insider media Space; import it first if it already exists."
  type        = string
  default     = "btcpp-insider"
  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$", var.media_bucket_name))
    error_message = "Use a valid lowercase Spaces bucket name."
  }
}

variable "media_region" {
  description = "Region of the Insider media Space (independent of the Droplet)."
  type        = string
  default     = "nyc3"
  validation {
    condition     = can(regex("^[a-z]+[0-9]+$", var.media_region))
    error_message = "Use a Spaces region slug such as nyc3."
  }
}

locals {
  media_hostname = "media.insider.${var.domain}"
}

# Bucket listing stays private. The app gives uploaded objects public-read ACLs.
resource "digitalocean_spaces_bucket" "insider_media" {
  name          = var.media_bucket_name
  region        = var.media_region
  acl           = "private"
  force_destroy = false

  cors_rule {
    allowed_origins = ["https://${var.subdomain}.${var.domain}", "https://insider.${var.domain}"]
    allowed_methods = ["PUT", "GET", "HEAD"]
    allowed_headers = ["Content-Type", "Cache-Control", "x-amz-acl"]
    max_age_seconds = 3600
  }

  lifecycle {
    prevent_destroy = true
  }
}

resource "digitalocean_certificate" "insider_media" {
  name    = replace(local.media_hostname, ".", "-")
  type    = "lets_encrypt"
  domains = [local.media_hostname]

  lifecycle {
    create_before_destroy = true
  }
}

resource "digitalocean_cdn" "insider_media" {
  origin           = digitalocean_spaces_bucket.insider_media.bucket_domain_name
  custom_domain    = local.media_hostname
  certificate_name = digitalocean_certificate.insider_media.name
  ttl              = 3600
}

resource "digitalocean_record" "insider_media" {
  domain = var.domain
  type   = "CNAME"
  name   = "media.insider"
  value  = "${digitalocean_cdn.insider_media.endpoint}."
  ttl    = 300
}

output "media_bucket" {
  value = digitalocean_spaces_bucket.insider_media.name
}

output "media_public_url" {
  value = "https://${digitalocean_cdn.insider_media.custom_domain}"
}

resource "digitalocean_spaces_bucket" "insider_backups" {
  name          = "btcpp-insider-backups"
  region        = var.media_region
  acl           = "private"
  force_destroy = false

  lifecycle {
    prevent_destroy = true
  }
}

output "backup_repository" {
  value = "s3:https://${digitalocean_spaces_bucket.insider_backups.endpoint}/${digitalocean_spaces_bucket.insider_backups.name}/insider-postgres"
}

# Only non-secret values: installed separately from application credentials.
output "media_environment" {
  value = join("\n", [
    "SPACES_ENDPOINT=https://${digitalocean_spaces_bucket.insider_media.endpoint}",
    "SPACES_REGION=${digitalocean_spaces_bucket.insider_media.region}",
    "SPACES_BUCKET=${digitalocean_spaces_bucket.insider_media.name}",
    "SPACES_PUBLIC_URL=https://${digitalocean_cdn.insider_media.custom_domain}",
    "",
  ])
  depends_on = [digitalocean_record.insider_media]
}
