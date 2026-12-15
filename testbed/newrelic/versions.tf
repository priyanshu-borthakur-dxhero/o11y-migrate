terraform {
  required_version = ">= 1.5.0"

  required_providers {
    newrelic = {
      source  = "newrelic/newrelic"
      version = "~> 3.100"
    }
  }
}

# The API key is NOT configured here. The provider reads it from the
# NEW_RELIC_API_KEY environment variable (a User API key, NRAK-...).
provider "newrelic" {
  account_id = var.account_id
  region     = var.region
}
