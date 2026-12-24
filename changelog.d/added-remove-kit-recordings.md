- The dev removal kit now removes or keeps a project's recordings as the
  owner's word says. Both choices first remove the project's capture switch and
  recording switch. `recordings delete` then removes the project's recordings
  folder whole. `recordings keep` gives the folder to root and the desk group,
  so the desk can read the kept recordings until the age rule deletes them. A
  project that was provisioned again after a removal still has its old mark: the
  kit removes that mark first, so a stopped removal goes on where it stopped. The
  kit refuses the project name `capture`, a recordings folder that is a link
  and a switch that is not a regular file. It refuses `recordings keep` when a
  file in the folder has a second link or the desk group does not exist. It
  opens no recording and prints no
  recording's name.
