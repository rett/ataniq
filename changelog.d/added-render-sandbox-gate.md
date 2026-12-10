- A managed lead whose root-owned inputs file names `sources.render_gate_dir`
  now gets a read-only bind of the render broker's gate folder at
  `/ataniq/render`, so its Qargi gate reaches `/ataniq/render/render.sock`,
  and its workload gets the render gate group as one supplementary group of
  its unit at that start. The row is opt-in and changes the profile digest only
  with it; the folder must be exactly the host layout's, the group stays
  memberless, and the broker's gate peers file still decides who it admits.
