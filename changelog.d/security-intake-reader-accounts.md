- `ataniq-intake verify --records-readers` writes its verification records into
  a folder that a group may read. Root prepares the folder, with the checking
  account as owner, the group of the readers and mode 02750. The group reads the
  records and not the raw output of a run, and can write nothing. Without the
  switch such a folder is refused, and with it one of any other mode is.
  `review` and `classify` take `--records-owner UID` together with `--records`
  and then read the shared folder of the account with that number, which must own
  it. They write nothing there. Without the new flags every records folder must
  belong to the caller and have mode 0700, as before.
