package pr

const prQuery = `
query($owner: String!, $name: String!, $number: Int!, $cursor: String) {
  viewer { login }
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      state
      headRefName baseRefName isDraft
      headRefOid
      baseRefOid
      isCrossRepository
      mergeStateStatus
      reviewDecision
      reviewRequests(first: 1) { totalCount }
      mergeable
      author { login }
      reviews(last: 100) { pageInfo { hasPreviousPage } nodes { author { login __typename } state submittedAt commit { oid } } }
      reviewThreads(first: 50, after: $cursor) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id
          isResolved
          isOutdated
          path
          line
          comments(first: 100) {
            nodes { id databaseId author { login } body createdAt url }
          }
          lastComment: comments(last: 1) {
            nodes { id databaseId author { login } body createdAt url }
          }
        }
      }
    }
  }
}
`

const checkQuery = `
query Checks($owner: String!, $name: String!, $sha: GitObjectID!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    object(oid: $sha) { ... on Commit {
      oid
      statusCheckRollup { contexts(first: 100, after: $cursor) {
        pageInfo { hasNextPage endCursor }
        nodes {
          __typename
          ... on CheckRun {
            name status conclusion startedAt detailsUrl
            checkSuite { app { id } workflowRun { event workflow { name } } }
          }
          ... on StatusContext { context state createdAt targetUrl }
        }
      } }
    } }
  }
}
`

const manualQuery = `
query Manual($owner: String!, $name: String!, $policy: String!, $base: String!, $head: String!) {
  repository(owner: $owner, name: $name) {
    defaultBranchRef { target { oid } }
    policy: object(expression: $policy) { ... on Blob { isTruncated text } }
    base: object(expression: $base) { ... on Tree { oid } }
    head: object(expression: $head) { ... on Tree { oid } }
  }
}
`
