- `ah-switch` now refuses a release when a drop-in folder of the host that
  applies to one of its units cannot be read: a loop of links, a link that
  climbs above the root, a missing permission or a listing that breaks off. It
  passed over such a folder before, with any drop-in in it. A folder that does
  not exist is still no fault, and a rollback still goes on.
