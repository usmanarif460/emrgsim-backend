package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"io/ioutil"
	"log"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

//go:embed build
var static embed.FS

func enableCors(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, accept, origin, Cache-Control, X-Requested-With")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT")
}

func getFileSystem() http.FileSystem {
	fsys, err := fs.Sub(static, "build")
	if err != nil {
		log.Fatal(err)
	}
	return http.FS(fsys)
}

type Error struct {
	Message string `json:"message"`
}

type Success struct {
	Message string `json:"message"`
}

type Credentials struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresIn int    `json:"refresh_expires_in"`
	refreshRate      time.Duration
}

type ActivateSIMRequest struct {
	ByPass    bool   `json:"bypass"`
	ProductId string `json:"product_id"`
	Subscriber
}

type Device struct {
	Id              string `json:"id"`
	OperatingSystem string `json:"operating_system"`
	Model           string `json:"model"`
	EID             string `json:"eid"`
}

type Subscriber struct {
	Email              string `json:"email"`
	FirstName          string `json:"first_name"`
	LastName           string `json:"last_name"`
	CountryOfResidence string `json:"country_of_residence"`
	Device             Device `json:"device"`
}

type Order struct {
	OperationType string `json:"operation_type"`
	SimType       string `json:"sim_type"`
	Country       string `json:"country"`
	Product       struct {
		Id string `json:"id"`
	} `json:"product"`
	Subscriber Subscriber `json:"subscriber"`
}

type ProductActivate struct {
	EID       string `json:"eid"`
	ProductId string `json:"product_id"`
}

type TruphoneAPI struct {
	connectApi string
	appId      string

	ctx      context.Context
	canceler context.CancelFunc

	tokenUrl     string
	refreshUrl   string
	clientId     string
	clientSecret string

	cred Credentials
}

var passport bytes.Buffer

var passportData = struct {
	passportImage  string
	passportNumber string
	firstName      string
	middleName     string
	lastName       string
	dob            string
	gender         string
	nationality    string
	streetAddress  string
	apartment      string
	city           string
	state          string
	country        string
	zip            string
	selfieImage    string
	validated      bool
}{}

var formData = map[string]*string{
	"passport-image":       &passportData.passportImage,
	"passport-number":      &passportData.passportNumber,
	"first-name":           &passportData.firstName,
	"middle-name-optional": &passportData.middleName,
	"last-name":            &passportData.lastName,
	"dob":                  &passportData.dob,
	"gender":               &passportData.gender,
	"nationality":          &passportData.nationality,
	"street-address":       &passportData.streetAddress,
	"apartment-optional":   &passportData.apartment,
	"city":                 &passportData.city,
	"state":                &passportData.state,
	"zip":                  &passportData.zip,
	"selfie-image":         &passportData.selfieImage,
	"country":              &passportData.country,
}

// Helper to get string from form or JSON with fallback keys
func getFormValue(r *http.Request, keys ...string) string {
	for _, key := range keys {
		val := r.FormValue(key)
		if val != "" {
			return val
		}
	}
	return ""
}

func UploadPassportFile(w http.ResponseWriter, r *http.Request) {
	enableCors(w)

	if strings.ToLower(r.Method) == "options" {
		w.WriteHeader(204)
		return
	}

	// Accept both form and JSON
	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") {
		var raw map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(Error{Message: err.Error()})
			return
		}
		passportData.passportImage = getString(raw, "passport-image", "passportImage")
		passportData.passportNumber = getString(raw, "passport-number", "passportNumber")
		passportData.firstName = getString(raw, "first-name", "firstName")
		passportData.middleName = getString(raw, "middle-name-optional", "middleName")
		passportData.lastName = getString(raw, "last-name", "lastName")
		passportData.dob = getString(raw, "dob", "dateOfBirth")
		passportData.gender = getString(raw, "gender")
		passportData.nationality = getString(raw, "nationality")
		passportData.streetAddress = getString(raw, "street-address", "streetAddress")
		passportData.apartment = getString(raw, "apartment-optional", "apartmentNo")
		passportData.city = getString(raw, "city")
		passportData.state = getString(raw, "state", "province")
		passportData.country = getString(raw, "country")
		passportData.zip = getString(raw, "zip", "postalCode")
		passportData.selfieImage = getString(raw, "selfie-image", "selfieImage")
		passportData.validated = false
	} else {
		err := r.ParseForm()
		if err != nil {
			log.Printf("Unable to parse form: %s", err)
			return
		}
		passportData.passportImage = getFormValue(r, "passport-image", "passportImage")
		passportData.passportNumber = getFormValue(r, "passport-number", "passportNumber")
		passportData.firstName = getFormValue(r, "first-name", "firstName")
		passportData.middleName = getFormValue(r, "middle-name-optional", "middleName")
		passportData.lastName = getFormValue(r, "last-name", "lastName")
		passportData.dob = getFormValue(r, "dob", "dateOfBirth")
		passportData.gender = getFormValue(r, "gender")
		passportData.nationality = getFormValue(r, "nationality")
		passportData.streetAddress = getFormValue(r, "street-address", "streetAddress")
		passportData.apartment = getFormValue(r, "apartment-optional", "apartmentNo")
		passportData.city = getFormValue(r, "city")
		passportData.state = getFormValue(r, "state", "province")
		passportData.country = getFormValue(r, "country")
		passportData.zip = getFormValue(r, "zip", "postalCode")
		passportData.selfieImage = getFormValue(r, "selfie-image", "selfieImage")
		passportData.validated = false
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(Success{Message: "Passport data stored"})
}

func GetPassportFile(w http.ResponseWriter, r *http.Request) {
	enableCors(w)

	if strings.ToLower(r.Method) == "options" {
		w.WriteHeader(204)
		return
	}

	json.NewEncoder(w).Encode(formData)
}

type Identification struct {
	Email string `json:"email"`
	// Name of person
	Name string `json:"name"`
	// Passport location of image
	Passport string `json:"passport"`
}

func (t *TruphoneAPI) OrderDetails(w http.ResponseWriter, r *http.Request) {
	order := r.URL.Query().Get("id")
	if order == "" {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("missing id query"))
		return
	}
	u, _ := url.Parse(t.connectApi + "/v2/orders/" + order)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}
	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{err.Error()})
		return
	}
	defer resp.Body.Close()

	io.Copy(w, resp.Body)
}

func (t *TruphoneAPI) OAuthSetCredentials(ctx context.Context) error {
	data := url.Values{}
	data.Add("grant_type", "client_credentials")
	data.Add("client_id", t.clientId)
	data.Add("client_secret", t.clientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.tokenUrl, bytes.NewBufferString(data.Encode()))
	if err != nil {
		return err
	}

	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: %s", resp.Status, data)
	}

	err = json.NewDecoder(resp.Body).Decode(&t.cred)
	if err != nil {
		return err
	}
	t.cred.refreshRate = time.Duration(t.cred.RefreshExpiresIn) * time.Minute
	t.cred.refreshRate /= 2
	return nil
}

func (t *TruphoneAPI) TokenRefresh(ctx context.Context) error {
	data := url.Values{}
	data.Add("grant_type", "refresh_token")
	data.Add("refresh_token", t.cred.RefreshToken)
	data.Add("client_id", t.clientId)
	data.Add("client_secret", t.clientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.refreshUrl, bytes.NewBufferString(data.Encode()))
	if err != nil {
		return err
	}

	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: %s", resp.Status, data)
	}

	err = json.NewDecoder(resp.Body).Decode(&t.cred)
	if err != nil {
		return err
	}

	t.cred.refreshRate = time.Duration(t.cred.RefreshExpiresIn) * time.Minute
	t.cred.refreshRate /= 2
	return nil
}

func (t *TruphoneAPI) GetProducts(w http.ResponseWriter, r *http.Request) {
	enableCors(w)
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()

	pageQuery := r.URL.Query().Get("page")
	if pageQuery != "" {
		_, err := strconv.Atoi(pageQuery)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(Error{Message: err.Error()})
			return
		}
	}

	u, err := url.Parse(fmt.Sprintf("%s%s?%s", t.connectApi, "/v2/products?", pageQuery))
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}

	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}
	defer resp.Body.Close()

	io.Copy(w, io.LimitReader(resp.Body, 1e6))
}

func (t *TruphoneAPI) Start() error {
	if t.ctx != nil {
		return errors.New("already started")
	}
	if err := t.OAuthSetCredentials(context.Background()); err != nil {
		return fmt.Errorf("unable to oauth credentials %s", err)
	}
	t.ctx, t.canceler = context.WithCancel(context.Background())
	go t.TokenRefreshLoop(t.ctx)
	return nil
}

func (t *TruphoneAPI) Stop() {
	t.canceler()
}

// TokenRefreshLoop refreshes the oauth credentials periodically
func (t *TruphoneAPI) TokenRefreshLoop(ctx context.Context) {
	for {
		select {
		case <-time.After(time.Minute):
			err := t.TokenRefresh(ctx)
			if err != nil {
				log.Printf("Unable to refresh token: %s\n", err)
				err := t.OAuthSetCredentials(ctx)
				if err != nil {
					log.Fatalf("Cannot oauth with server: %s", err)
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

type Subscriptions struct {
	Data []struct {
		Id    string `json:"id"`
		SimId string `json:"sim_id"`
	} `json:"data"`
}

func (t *TruphoneAPI) CancelSubscriptions(w http.ResponseWriter, r *http.Request) {
	u, _ := url.Parse(t.connectApi + "/v2/subscriptions")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}
	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(Error{err.Error()})
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{fmt.Sprintf("%s: %s", resp.Status, data)})
		return
	}

	var subscriptions Subscriptions
	err = json.NewDecoder(resp.Body).Decode(&subscriptions)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{err.Error()})
		return
	}

	responses := make([]string, 0)
	for i := range subscriptions.Data {
		err := t.ExpireSubscription(r.Context(), subscriptions.Data[i].Id)
		if err != nil {
			responses = append(responses, err.Error())
		} else {
			responses = append(responses, "Expired: "+subscriptions.Data[i].Id)
		}
	}
	json.NewEncoder(w).Encode(responses)
}

func (t *TruphoneAPI) ExpireSubscription(ctx context.Context, subscriptionId string) error {
	u, _ := url.Parse(t.connectApi + fmt.Sprintf("/v2/subscriptions/%s/expire", subscriptionId))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: %s", resp.Status, data)
	}
	return nil
}

type SIMs struct {
	Data []struct {
		ICCID string `json:"iccid"`
	} `json:"data"`
}

func (t *TruphoneAPI) DeleteSIMs(w http.ResponseWriter, r *http.Request) {
	u, _ := url.Parse(t.connectApi + "/v2/sims")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}
	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(Error{err.Error()})
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{fmt.Sprintf("%s: %s", resp.Status, data)})
		return
	}

	var sims SIMs
	err = json.NewDecoder(resp.Body).Decode(&sims)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{err.Error()})
		return
	}

	responses := make([]string, 0)
	for i := range sims.Data {
		err := t.DeleteSIM(r.Context(), sims.Data[i].ICCID)
		t.GetSIM(r.Context(), sims.Data[i].ICCID)
		if err != nil {
			responses = append(responses, err.Error())
		} else {
			responses = append(responses, "Expired: "+sims.Data[i].ICCID)
		}
	}
	json.NewEncoder(w).Encode(responses)
}

func (t *TruphoneAPI) DeleteSIM(ctx context.Context, simId string) error {
	u, _ := url.Parse(t.connectApi + fmt.Sprintf("/v2/sims/%s", simId))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return err
	}

	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: %s", resp.Status, data)
	}
	return nil
}

func (t *TruphoneAPI) GenerateEmail(w http.ResponseWriter, req *http.Request) {
	smtpServer := "smtpout.secureserver.net"
	auth := smtp.PlainAuth(
		"",
		"kenya-immigration@emrgsim.com",
		"testpass!!123",
		smtpServer,
	)

	from := mail.Address{"Kenya Immigration - eVisa", "kenya-immigration@emrgsim.com"}
	to := mail.Address{"Philip Mbonye", "philip@peakbw.com"}
	title := "EmrgSIM Activation Code"
	body := strings.Join([]string{
		"<html><body>",
		"Hello <b>Philip Mbonye</b>,<br><br>",
		"Your activation Code: <b>364349</b><br><br>",
		"Thanks,<br> Your EmrgSIM Team<br><br><br>",
		"<img src='http://kaa-emrgsim.herokuapp.com/static/media/logo.15992e2b.png'>",
		"</body></html>",
	}, "")

	header := make(map[string]string)
	header["From"] = from.String()
	header["To"] = to.String()
	header["Subject"] = title
	header["MIME-Version"] = "1.0"
	header["Content-Type"] = "text/html; charset=\"utf-8\""
	header["Content-Transfer-Encoding"] = "base64"

	message := ""
	for k, v := range header {
		message += fmt.Sprintf("%s: %s\r\n", k, v)
	}

	message += "\r\n" + base64.StdEncoding.EncodeToString([]byte(body))

	// Connect to the server, authenticate, set the sender and recipient,
	// and send the email all in one step.
	err := smtp.SendMail(
		smtpServer+":587",
		auth,
		from.Address,
		[]string{to.Address, "info@emrgtechnologies.com", "daleaguemp3@gmail.com", "daleannin@gmail.com"},
		[]byte(message),
	)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(err.Error()))
		return
	}

	w.Write([]byte("Success"))
}

type SIM struct {
	Status  string `json:"status"`
	SimType string `json:"sim_type"`
}

func (t *TruphoneAPI) GetSIM(ctx context.Context, simId string) error {
	u, _ := url.Parse(t.connectApi + fmt.Sprintf("/v2/sims/%s", simId))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}

	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: %s", resp.Status, data)
	}

	var sim SIM
	err = json.NewDecoder(resp.Body).Decode(&sim)
	log.Println(sim)
	return err
}

func (t *TruphoneAPI) ActivateProduct(w http.ResponseWriter, r *http.Request) {
	var activateReq ActivateSIMRequest
	err := json.NewDecoder(r.Body).Decode(&activateReq)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}
	if !passportData.validated && !activateReq.ByPass {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()

	u, err := url.Parse(t.connectApi + "/v2/orders")

	buf := bytes.Buffer{}
	order := Order{
		OperationType: "ACTIVATION",
		SimType:       "ESIM",
		// we need to get the country
		Country: "US",
		Subscriber: Subscriber{
			Email:              "john@doe.com",
			FirstName:          "John",
			LastName:           "Doe",
			CountryOfResidence: "US",
			Device: Device{
				OperatingSystem: "ios",
				Model:           "iPhone",
				// what is this Id for? docs aren't too clear
				Id:  "89049032005008882600041980860594",
				EID: "89049032005008882600041980860594",
			},
		},
	}

	order.Product.Id = activateReq.ProductId

	// real subscriber, above subscriber with the jonh doe stuff is just a test
	order.Subscriber = activateReq.Subscriber

	// we have to use for the demo so override for now
	// order.Product.Id = "kn8etk9XBX0gG7pFP5KErXvWVNN4jOERTMVMNEkX-Ak="

	err = json.NewEncoder(&buf).Encode(&order)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), &buf)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}
	req.Header.Set("X-Correlation-Id", t.appId)
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.cred.AccessToken))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{err.Error()})
		return
	}
	defer resp.Body.Close()

	data, err := ioutil.ReadAll(io.LimitReader(resp.Body, 1e3))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(Error{err.Error()})
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(Error{fmt.Sprintf("%s: %s", resp.Status, data)})
		return
	}

	log.Println(string(data))

	for name := range formData {
		*formData[name] = ""
	}
	passportData.validated = false

	json.NewEncoder(w).Encode(Success{"SUCCESS"})
}

// VisaData struct and storage
type VisaData struct {
	FullName      string `json:"full_name"`
	ApplicationID string `json:"application_id"`
	ValidUntil    string `json:"valid_until"`
	DateOfBirth   string `json:"date_of_birth"`
	VisaImage     string `json:"visa_image"`
}

var visaDataStore = struct {
	data *VisaData
}{}

// Handler to store visa data (POST)
func StoreVisaData(w http.ResponseWriter, r *http.Request) {
	enableCors(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	// Use a map to flexibly handle both camelCase and snake_case
	var raw map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(Error{Message: err.Error()})
		return
	}

	visa := VisaData{
		FullName:      getString(raw, "full_name", "name"),
		ApplicationID: getString(raw, "application_id", "applicationId"),
		ValidUntil:    getString(raw, "valid_until", "validUntil"),
		DateOfBirth:   getString(raw, "date_of_birth", "dateOfBirth"),
		VisaImage:     getString(raw, "visa_image", "visa-image"),
	}

	visaDataStore.data = &visa
	json.NewEncoder(w).Encode(Success{Message: "Visa data stored"})
}

// Handler to get visa data (GET)
func GetVisaData(w http.ResponseWriter, r *http.Request) {
	enableCors(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if visaDataStore.data == nil {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(Error{Message: "No visa data found"})
		return
	}
	json.NewEncoder(w).Encode(visaDataStore.data)
}

func main() {
	port := flag.Int("port", 8088, "set port of the api")
	flag.Parse()
	if portEnv := os.Getenv("PORT"); portEnv != "" {
		var err error
		*port, err = strconv.Atoi(portEnv)
		if err != nil {
			log.Fatal(err)
		}
	}

	if *port < 1 {
		log.Fatal("Required port is missing")
	}
	tr := &TruphoneAPI{
		appId:        fmt.Sprintf("Test-%s", time.Now().Format(time.RFC3339)),
		tokenUrl:     "https://services.truphone.com/auth/realms/tru-staff/protocol/openid-connect/token",
		refreshUrl:   "https://services.truphone.com/auth/realms/tru-staff/protocol/openid-connect/token",
		clientId:     "peakbandwidth_preprod",
		clientSecret: "242977d3-64ca-4c0f-9767-151677225805",
		connectApi:   "https://services.truphone.com/connect-api-preprod",
	}
	if err := tr.Start(); err != nil {
		log.Fatalf("Unable to start truhphane %s", err)
	}
	defer tr.Stop()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/products", tr.GetProducts)
	mux.HandleFunc("/api/activate_product", tr.ActivateProduct)
	mux.HandleFunc("/api/subscriptions/cancel_all", tr.CancelSubscriptions)
	mux.HandleFunc("/api/sims/delete_all", tr.DeleteSIMs)
	mux.HandleFunc("/api/email", tr.GenerateEmail)
	mux.HandleFunc("/api/passport_data", UploadPassportFile)
	mux.HandleFunc("/api/orders", tr.OrderDetails)
	mux.HandleFunc("/api/get_passport_data", GetPassportFile)
	mux.HandleFunc("/api/validate_passport", func(writer http.ResponseWriter, request *http.Request) {
		passportData.validated = true

	})
	mux.HandleFunc("/api/visa-data", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			StoreVisaData(w, r)
		} else if r.Method == http.MethodGet {
			GetVisaData(w, r)
		} else if r.Method == http.MethodOptions {
			enableCors(w)
			w.WriteHeader(http.StatusNoContent)
		} else {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		filepath := r.URL.Path
		if r.URL.Path == "" || r.URL.Path == "/" {
			filepath = "build/index.html"
		} else {
			filepath = "build" + r.URL.Path
		}
		fs, err := static.Open(filepath)
		if err != nil {
			filepath = "build/index.html"
			fs, err = static.Open("build/index.html")
		}
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(Error{err.Error()})
			return
		}
		defer fs.Close()

		ctype := mime.TypeByExtension(filepath)
		if strings.Contains(filepath, "svg") {
			ctype = "image/svg+xml"
		}
		w.Header().Set("Content-Type", ctype)
		io.Copy(w, fs)
	})

	l, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	defer l.Close()

	log.Printf("Server finished: %s", http.Serve(l, mux))
}

func getString(data map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if value, ok := data[key]; ok {
			if str, ok := value.(string); ok {
				return str
			}
		}
	}
	return ""
}
