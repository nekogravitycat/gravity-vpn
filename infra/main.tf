terraform {
  required_providers {
    vultr = {
      source  = "vultr/vultr"
      version = "2.34.1"
    }
  }
}

module "vpn" {
  source     = "./modules/vultr"
  deployment = var.deployment
  user_data  = var.user_data
}
