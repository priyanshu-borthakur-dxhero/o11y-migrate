# Step 3 of the small-step migration test: RED for inferred (external) services.
# Rate and duration come from the unsampled external metric; the error rate comes
# from client spans (sampled), as a percentage so sampling cancels out.
resource "newrelic_one_dashboard" "inferred_step3" {
  name        = "${local.name_prefix}Inferred services step 3 - outbound RED"
  account_id  = var.account_id
  permissions = "public_read_only"
  description = "Outbound HTTP calls from the Java storefront services, by caller and external host."

  page {
    name = "Inferred services"

    widget_line {
      title  = "External call rate by caller and host (rpm)"
      row    = 1
      column = 1
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT rate(count(apm.service.external.host.duration), 1 minute) FROM Metric WHERE ${local.app_filter} FACET appName, external.host TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "External call error rate by caller (%)"
      row    = 1
      column = 5
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT percentage(count(*), WHERE http.statusCode >= 400) FROM Span WHERE entity.name IN (${local.app_list}) AND span.kind = 'client' FACET entity.name TIMESERIES AUTO"
      }
    }

    widget_line {
      title  = "External call avg duration by caller and host (s)"
      row    = 1
      column = 9
      width  = 4
      height = 3
      nrql_query {
        account_id = var.account_id
        query      = "SELECT average(apm.service.external.host.duration) FROM Metric WHERE ${local.app_filter} FACET appName, external.host TIMESERIES AUTO"
      }
    }
  }
}
