// Package haprod names EasyManager to the shared HA module
// (github.com/Easy5GCore/EasyCore-HA): its directories (/etc/easymanager,
// /var/lib/easymanager, /run/easymanager), units (easymanager-ha-*), MariaDB
// database and the texts it writes. Every package that uses the module
// imports it, so the names are set before anything reads them.
package haprod

import "github.com/Easy5GCore/EasyCore-HA/hanode"

// Databases are the MariaDB databases of an EasyManager node: the app database
// alone (a re-seed and an archive dump it; the binary log replicates the whole
// server).
var Databases = []string{"easymanager"}

// Product is EasyManager as the HA module sees it: MariaDB only (no MongoDB),
// the app's account copied at a re-seed (the installer creates it before a
// pair's binary log exists) and no GTP-C restart counters.
var Product = hanode.Product{
	Name:         "easymanager",
	Display:      "EasyManager",
	Databases:    Databases,
	CopyAccounts: true,
}

func init() {
	if err := hanode.Configure(Product); err != nil {
		panic("EasyManager HA product: " + err.Error())
	}
}
