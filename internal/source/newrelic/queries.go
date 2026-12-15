package newrelic

// NerdGraph documents used by Discover. All are plain queries (the client
// refuses anything else).
//
// SCHEMA CONFIDENCE: these were written from knowledge of the public NerdGraph
// schema and have not been run against a live account. Places where field
// names or nesting are the least certain are marked "UNSURE" below; if the API
// rejects a document, the GraphQL error message names the offending field and
// the fix is local to this file (plus the matching struct in discover.go).

// entitySearch: results is a paged connection (nextCursor + entities).
// UNSURE: `entityType` as the enum-like string (APM_APPLICATION_ENTITY,
// HOST_ENTITY, BROWSER_APPLICATION_ENTITY, DASHBOARD_ENTITY, WORKLOAD_ENTITY);
// the same value is available as `__typename`.
const qEntitySearch = `query EntitySearch($query: String!, $cursor: String) {
  actor {
    entitySearch(query: $query) {
      results(cursor: $cursor) {
        nextCursor
        entities {
          guid
          name
          entityType
          domain
          permalink
          tags { key values }
          ... on DashboardEntityOutline { dashboardParentGuid }
        }
      }
    }
  }
}`

// Dashboard by entity GUID.
// UNSURE: DashboardVariable subfields (defaultValues.value.string,
// isMultiSelection, items{title value}, nrqlQuery{accountIds query},
// replacementStrategy). If a variable subfield is rejected, trim it here.
const qDashboard = `query Dashboard($guid: EntityGuid!) {
  actor {
    entity(guid: $guid) {
      guid
      name
      ... on DashboardEntity {
        description
        pages {
          guid
          name
          description
          widgets {
            id
            title
            visualization { id }
            layout { column row width height }
            rawConfiguration
          }
        }
        variables {
          name
          title
          type
          isMultiSelection
          replacementStrategy
          defaultValues { value { string } }
          items { title value }
          nrqlQuery { accountIds query }
        }
      }
    }
  }
}`

const qPolicies = `query Policies($accountId: Int!, $cursor: String) {
  actor {
    account(id: $accountId) {
      alerts {
        policiesSearch(cursor: $cursor) {
          nextCursor
          policies { id name incidentPreference }
        }
      }
    }
  }
}`

// NRQL conditions. VERIFIED live 2026-12-10: runbookUrl, violationTimeLimitSeconds,
// signal.fillOption and signal.fillValue exist.
// UNSURE: `terms` and `type` live on the AlertsNrqlCondition interface;
// `baselineDirection` only exists on the baseline subtype (hence the inline
// fragment). signal.aggregationDelay/aggregationTimer are null unless the
// method is EVENT_FLOW / EVENT_TIMER respectively. Outlier conditions have
// extra fields (expectedGroups, openViolationOnGroupOverlap) that are not
// modelled and so are not requested.
const qConditions = `query Conditions($accountId: Int!, $cursor: String) {
  actor {
    account(id: $accountId) {
      alerts {
        nrqlConditionsSearch(cursor: $cursor) {
          nextCursor
          nrqlConditions {
            id
            policyId
            name
            description
            enabled
            type
            nrql { query }
            terms { priority operator threshold thresholdDuration thresholdOccurrences }
            runbookUrl
            violationTimeLimitSeconds
            signal { aggregationWindow aggregationMethod aggregationDelay aggregationTimer slideBy fillOption fillValue }
            expiration { expirationDuration openViolationOnExpiration closeViolationsOnExpiration }
            ... on AlertsNrqlBaselineCondition { baselineDirection }
          }
        }
      }
    }
  }
}`

// Workflows (alerts -> notification routing). Policies are referenced through
// the issuesFilter predicate with attribute "labels.policyIds".
// VERIFIED live 2026-12-10: the field is `workflowEnabled` (aliased to `enabled`
// so the decoder is unchanged); destinationConfigurations{channelId name type}
// and issuesFilter{predicates{attribute operator values}} exist.
const qWorkflows = `query Workflows($accountId: Int!, $cursor: String) {
  actor {
    account(id: $accountId) {
      aiWorkflows {
        workflows(cursor: $cursor) {
          nextCursor
          entities {
            id
            name
            enabled: workflowEnabled
            destinationConfigurations { channelId name type }
            issuesFilter { predicates { attribute operator values } }
          }
        }
      }
    }
  }
}`

// Destinations hold the address (email recipients, webhook URL). Only
// key/value properties are requested; secure values are never exposed by the
// API and are not asked for.
const qDestinations = `query Destinations($accountId: Int!, $cursor: String) {
  actor {
    account(id: $accountId) {
      aiNotifications {
        destinations(cursor: $cursor) {
          nextCursor
          entities {
            id
            name
            type
            active
            properties { key value }
          }
        }
      }
    }
  }
}`

// Channels bind a destination to a product/template; workflows reference
// channel ids. UNSURE: channels(...) paging shape matches destinations(...).
const qChannels = `query Channels($accountId: Int!, $cursor: String) {
  actor {
    account(id: $accountId) {
      aiNotifications {
        channels(cursor: $cursor) {
          nextCursor
          entities {
            id
            name
            type
            destinationId
            properties { key value }
          }
        }
      }
    }
  }
}`
