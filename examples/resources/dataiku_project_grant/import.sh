# A grant to a group: <project_key>/group/<group>
terraform import dataiku_project_grant.analysts ANALYTICS/group/analysts

# A grant to a user: <project_key>/user/<login>
terraform import dataiku_project_grant.auditor ANALYTICS/user/ada
