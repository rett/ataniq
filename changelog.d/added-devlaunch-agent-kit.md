- The dev agent kit, `qualification/devlaunch/agent-kit.sh`, renders a managed
  lead's version 2 inputs file, its sources and a copy of the stand-in agent
  for the scratch machine, and prints the root steps that provision the lead:
  the workspace and the lead's clone, the agent's copy, the sandbox inputs
  with their lock, the prepare mode run as the workload user, and the stamp.
  It runs none of them and starts nothing; agents run only `--dry` and
  `--self-test`, and the lead runs `--write` on the scratch machine only.
