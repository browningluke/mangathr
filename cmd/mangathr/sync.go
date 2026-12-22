package main

import "github.com/spf13/cobra"

func syncCmd() *cobra.Command { return &cobra.Command{Use: "sync", Hidden: true} }
