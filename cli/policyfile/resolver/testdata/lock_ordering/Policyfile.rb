# Exercises the parts of the lock chef orders or canonicalizes by hand:
# duplicate run_list items (Chef::RunList drops an item equal to one already
# present, so 'app' and 'recipe[app]' collapse but 'app::default' stays),
# named run lists kept in declaration order rather than sorted, float
# attributes (the revision_id canonicalizes them with "%.15g") and
# metadata.json dependencies kept in the file's order.
name 'lock_ordering'
run_list 'app', 'recipe[app]', 'app::default', 'recipe[app::extra]', 'app'
named_run_list :zulu, 'app::extra', 'recipe[app::extra]'
named_run_list :alpha, 'app'
cookbook 'app', path: 'cookbooks/app'
cookbook 'zlib', path: 'cookbooks/zlib'
cookbook 'alib', path: 'cookbooks/alib'
default['ratio'] = 3.0
default['tiny'] = 0.1
default['huge'] = 1.0e20
default['sum'] = 0.1 + 0.2
default['count'] = 3
override['scale']['factor'] = 2.5
override['scale']['list'] = [1.0, 2, 1.0e-5]
