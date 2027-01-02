# Model access per team

A group for each team, a connection for each model provider account, and
every connection usable only by the teams named on it. The provider keys go
to DSS and are never written to a plan or to state.

It answers three questions a platform team gets asked about generative AI on
a shared instance: who can use which models, where the keys are, and what it
takes to change either.

This is the DSS side only. The provider accounts and their keys exist
already.

## What has to exist first

- DSS, and an admin API key for it in `DATAIKU_API_KEY`.
- Terraform 1.11 or later, for write-only arguments and ephemeral variables.
- The provider keys, in whatever you keep secrets in.

## Running it

```bash
export DATAIKU_API_KEY=...
export TF_VAR_dss_url=https://dss.example.com
export TF_VAR_llm_api_keys='{"openai-general":"...","anthropic-support":"..."}'
terraform init
terraform apply
```

The defaults make two teams and three connections. Replace `teams` and
`llm_connections` with your own. The output lists what each team ends up
with:

```
access = {
  "customer-support" = ["anthropic-support", "openai-general"]
  "fraud-analytics"  = ["bedrock-fraud", "openai-general"]
}
```

## Changing things afterwards

| To | Change | Keys needed on that run |
|----|--------|-------------------------|
| Give a team a connection, or take one away | `teams` on the connection | None |
| Rotate a key | `key_version` on the connection, and the new key in `llm_api_keys` | That connection's |
| Add a provider account | A new entry in `llm_connections` | The new connection's |
| Change a connection's settings | `params_json` and `key_version` on the connection | That connection's |

A run that only changes who may use a connection needs no keys at all, so
the person who looks after team access does not have to hold the secrets.

Changing `key_version` without supplying the key sends the settings with no
key in them, and the connection loses the one it had. That is the one way to
break a connection from here.

If your groups come from a directory, they exist already. Delete the
`dataiku_group` resource and put their names straight into `allowed_groups`.

## Where the keys are

`llm_api_keys` is an ephemeral variable and `params_json_wo` is a write-only
argument. Terraform uses the keys while it runs and keeps them in neither the
plan nor the state.

What state does hold is the connection as DSS returns it, and DSS returns
the key encrypted with the instance's own key material, 73 characters
starting `e:AE`. That is not the key and is no use without the instance, but
it is a reason to keep treating the state file as sensitive.

## Three traps

**DSS drops a setting it does not know, and says nothing.** A Vertex AI
connection sent with a field named `gcpProject` was created, answered 200,
and had no such field afterwards. Copy setting names from a connection that
exists, with the `dataiku_connection` data source or from the interface,
rather than from memory.

**A value it does not know is replaced, and it says nothing.** `auditingMode`
kept `METADATA_ONLY` and `NONE` as sent. `FULL`, `ALL`, `DISABLED` and a
made-up value were all stored as `METADATA_ONLY`.

**The key marker is per connection for a reason.** One marker for every
connection would send every connection's settings again when one key is
rotated, and any connection whose key was not supplied on that run would
lose it.

## What was run

On DSS 15.2.0 and on 14.7.0, each in Docker with no licence installed, on
2027-01-01, with made-up keys:

- The example applied from empty with two teams and an OpenAI, an Anthropic
  and a Bedrock connection, and planned clean afterwards.
- Each connection was restricted to the groups asked for, and the two with
  keys held them encrypted.
- A team was taken off a shared connection on a run given no keys. The
  connection kept its key and its settings.
- One key was rotated on a run given only that key. The other connection
  kept its own.
- None of the keys was in the state file after any of those steps.
- Destroy removed the connections and the groups.

`TestAccExampleLLMAccess` repeats all of it against this directory, in CI
against the provider's test double and against a real instance when one is
configured. Azure OpenAI, Vertex AI and Mistral connections were created and
read back through the API of DSS 15.2.0, not through this example.

## What was not

- No model was called. The keys were made up, so nothing here shows a team
  member getting an answer from a model, or being refused one they are not
  cleared for.
- Cost quotas and rate limits. DSS keeps them in its general settings, and
  Dataiku lists custom quotas under a paid add-on. They are not set here and
  writing them was not tried.
- Any DSS version older than 14.7.0.
