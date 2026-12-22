//go:build tgrecord

// Command record sends the texts of testdata/telegram to Telegram itself with a test bot and
// writes down what it answers. TestRecorded then holds package tgtext to that.
//
//  1. Make a bot with @BotFather for this alone, not the bot of a service, and write it a word.
//
//  2. In the root of the repository, with the token in the environment and nowhere else:
//
//     TGRECORD_TOKEN=… go run -tags tgrecord ./internal/tgtext/record
//
// The bot answers whoever wrote to it last, a message a second, some ten minutes in all. What
// it has recorded is kept when it stops, and the next run goes on from there; -again starts over.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"time"
)

const (
	telegramAPI = "https://api.telegram.org"
	samplesDir  = "internal/tgtext/testdata/telegram"
	// pause: Telegram lets a bot write to one chat about once a second.
	pause = time.Second
)

func main() {
	again := flag.Bool("again", false, "record the texts that have an answer too")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	token := os.Getenv("TGRECORD_TOKEN")
	if token == "" {
		log.Fatal("TGRECORD_TOKEN is not set: the token of a test bot")
	}
	if err := run(ctx, newBot(telegramAPI, token), samplesDir, *again, pause); err != nil {
		log.Fatal(err)
	}
}

// run records every sample of dir that has no answer in the file of answers yet, or every one.
func run(ctx context.Context, b *bot, dir string, again bool, pause time.Duration) (err error) {
	texts, err := readTexts(dir)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, answersFile)
	book, err := readAnswers(file)
	if err != nil {
		return err
	}
	if again {
		book = nil
	}
	chat, err := b.lastChat(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, book.write(file)) }()
	for i, t := range texts {
		if book.has(t) {
			continue
		}
		answer, err := b.send(ctx, chat, t)
		if err != nil {
			return fmt.Errorf("text %d of %d: %w", i+1, len(texts), err)
		}
		book = append(book, record{text: t, Answer: answer})
		log.Printf("%d of %d", i+1, len(texts))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
	return nil
}
