# The id is the key's id, as the dataiku_personal_api_keys data source lists
# it. It is not the secret.
terraform import dataiku_personal_api_key.pipeline XV4yFXuxxFEAZyht

# An imported key has no secret in state: DSS shows it only when the key is
# made. Importing a key somebody made by hand and then removing the resource
# is how that key is revoked.
