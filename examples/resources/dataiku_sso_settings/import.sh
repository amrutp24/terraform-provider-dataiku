# There is one of these per instance, so the id is ignored and any value
# works. "sso_settings" is what the resource reports afterwards.
terraform import dataiku_sso_settings.instance sso_settings

# The import fills settings_json with everything the instance holds except
# the secrets, which DSS never returns. Destroying an imported resource
# leaves the settings as they are.
