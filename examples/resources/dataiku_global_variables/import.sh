# There is one of these per instance, so the id is ignored and any value
# works. "global_variables" is what the resource reports afterwards.
terraform import dataiku_global_variables.instance global_variables

# Importing records no previous values, so destroying an imported resource
# leaves the variables as they are instead of putting older ones back.
