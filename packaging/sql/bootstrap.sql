-- Creates the EasyManager management database and its account. The account
-- authenticates with unix_socket: only the OS user "easymanager" can use it.
CREATE DATABASE IF NOT EXISTS easymanager CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS 'easymanager'@'localhost' IDENTIFIED VIA unix_socket;
GRANT ALL PRIVILEGES ON easymanager.* TO 'easymanager'@'localhost';
FLUSH PRIVILEGES;
