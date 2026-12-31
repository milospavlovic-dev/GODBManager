GODBManager - Microsoft SQL Server in the browser, for Linux on x86_64
https://github.com/milospavlovic-dev/GODBManager

On your own computer, without sudo:

    ./install.sh --desktop

Then start GODBManager from the application menu.

For several people, as a service with HTTPS. List the SQL Servers they may
connect to:

    sudo ./install.sh --service --servers "sql01;sql02,1500"

To update, unpack the new package and run the same install.sh again: data and
settings stay. All options: ./install.sh --help
